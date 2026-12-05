package files

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/provider"
	"github.com/swayam5342/tributary/internal/storage"
)

const kib = 1 << 10

// splitting lets files split, in parts as small as one Drive chunk.
func (f *uploadFixture) splitting(t *testing.T) {
	t.Helper()
	f.setting(t, "split_files_enabled", "true")
	f.storage.SetPartSizes(align, align)
}

// pattern is a body whose bytes say where they are, so a misplaced range shows.
func pattern(size int) []byte {
	body := make([]byte, size)
	for i := range body {
		body[i] = byte(i % 251)
	}
	return body
}

// sendPieces uploads a body in the pieces the session asks for, or all at once.
func (f *uploadFixture) sendPieces(t *testing.T, userID uuid.UUID, folder *uuid.UUID, name string, body []byte) File {
	t.Helper()
	session, err := f.service.BeginUpload(f.ctx, userID, BeginUploadInput{Name: name, ContentType: "application/octet-stream", FolderID: folder, Size: int64(len(body)), LastModified: 1})
	if err != nil {
		t.Fatalf("BeginUpload: %v", err)
	}
	for session.File == nil {
		start := session.Received
		end := int64(len(body))
		if n, ok := pieceBytes(session); ok {
			end = start + n
		}
		session, err = f.service.PutUploadChunk(f.ctx, userID, session.ID, start, end-start, bytes.NewReader(body[start:end]))
		if err != nil {
			t.Fatalf("PutUploadChunk at %d: %v", start, err)
		}
	}
	return *session.File
}

// partsIn lists the parts an account holds, by name.
func (f *uploadFixture) partsIn(email string) map[string]provider.Object {
	parts := map[string]provider.Object{}
	for _, object := range f.account(email).Snapshot() {
		if object.Properties[partTag] != "" {
			parts[object.Name] = object
		}
	}
	return parts
}

func TestSplitFiles(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	tests := []struct {
		name string
		run  func(*testing.T, *uploadFixture)
	}{
		{"a file too big for any account is split", testSplitUpload},
		{"nothing splits with the switch off", testSplitOff},
		{"a file that fits isn't split", testSplitOnlyWhenNeeded},
		{"an encrypted file splits on frames", testSplitEncrypted},
		{"changes reach every part", testSplitChanges},
		{"links and moves are refused", testSplitRefusals},
		{"parts are copied to accounts other than their own", testSplitCopies},
		{"a part whose account fails is read from its copy", testSplitCopyRead},
		{"a gone part carries on from its copy", testSplitCopyPromoted},
		{"removing an account keeps split files whose parts have copies", testSplitCopyKeptOnRemove},
		{"unmarking or deleting removes the part copies", testSplitCopyReleased},
		{"a part moved onto its copy's account lets the copy go", testSplitCopyMoveOnto},
		{"a lost database brings part copies back", testSplitCopyRecovered},
		{"a part copy stands in for a part lost with the database", testSplitCopyStandsIn},
		{"emptying an account moves its parts", testSplitEmpty},
		{"a sync puts a lost file back together", testSplitSyncReassembles},
		{"a gone part removes the file and says so", testSplitPartGone},
		{"removing an account removes split files in it", testSplitAccountRemoved},
		{"a cancelled upload's finished parts are removed", testSplitCancel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, `TRUNCATE users, settings, audit_events CASCADE`); err != nil {
				t.Fatalf("reset database: %v", err)
			}
			f := newUploadFixture(t, pool)
			f.service.transferWait = time.Millisecond
			f.splitting(t)
			tt.run(t, f)
		})
	}
}

// twoAccounts links two accounts that each hold 768 KiB, so 1 MiB has to split.
func (f *uploadFixture) twoAccounts(t *testing.T, userID uuid.UUID) (a, b uuid.UUID) {
	t.Helper()
	return f.link(t, userID, "a@gmail.com", 768*kib), f.link(t, userID, "b@gmail.com", 768*kib)
}

func testSplitUpload(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b := f.twoAccounts(t, user)
	body := pattern(1024 * kib)

	session, err := f.service.BeginUpload(f.ctx, user, BeginUploadInput{Name: "big.bin", ContentType: "application/octet-stream", Size: int64(len(body)), LastModified: 1})
	if err != nil {
		t.Fatalf("BeginUpload: %v", err)
	}
	// A piece is cut at the end of the part, and the answer says where the next starts.
	if n, ok := pieceBytes(session); !ok || n != 768*kib {
		t.Fatalf("piece_bytes = %d, %v", n, ok)
	}
	session, err = f.service.PutUploadChunk(f.ctx, user, session.ID, 0, int64(len(body)), bytes.NewReader(body))
	if err != nil {
		t.Fatalf("PutUploadChunk: %v", err)
	}
	if session.Received != 768*kib || session.File != nil {
		t.Fatalf("after the first part: %+v", session)
	}
	// Both parts' space is held, so a second upload can't count on it.
	if _, err := f.service.BeginUpload(f.ctx, user, BeginUploadInput{Name: "next.bin", Size: 600 * kib, LastModified: 1}); !errors.Is(err, storage.ErrStorageFull) {
		t.Errorf("a second upload: err = %v", err)
	}
	session = f.put(t, user, session.ID, session.Received, string(body[session.Received:]))
	if session.File == nil || session.File.Parts != 2 {
		t.Fatalf("finished: %+v", session)
	}
	file := *session.File
	if file.ConnectionID != a {
		t.Errorf("part 0 is in %s, want a", file.ConnectionID)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Fatal("the content doesn't match")
	}
	// A range across the boundary reads from both accounts.
	got := f.read(t, user, file.ID, &provider.ByteRange{Start: 768*kib - 10, End: 768*kib + 9})
	if !bytes.Equal(got, body[768*kib-10:768*kib+10]) {
		t.Error("a range across the parts doesn't match")
	}
	if parts := f.partsIn("a@gmail.com"); len(parts) != 1 || parts["big.bin (part 1 of 2)"].Size != 768*kib {
		t.Errorf("a holds %+v", parts)
	}
	if parts := f.partsIn("b@gmail.com"); len(parts) != 1 || parts["big.bin (part 2 of 2)"].Size != 256*kib {
		t.Errorf("b holds %+v", parts)
	}
	if got := f.record(t, user, file.ID).contentHash; got == "" {
		t.Error("a plain split file has no content hash")
	}
	if n := f.count(t, `SELECT count(*) FROM file_parts WHERE connection_id = $1`, b); n != 1 {
		t.Errorf("b has %d parts recorded", n)
	}
	if n := f.count(t, `SELECT count(*) FROM upload_parts WHERE object_id IS NULL`); n != 0 {
		t.Errorf("%d upload parts unfinished", n)
	}
}

func testSplitOff(t *testing.T, f *uploadFixture) {
	f.setting(t, "split_files_enabled", "false")
	user := f.user(t)
	f.twoAccounts(t, user)
	if _, err := f.service.BeginUpload(f.ctx, user, BeginUploadInput{Name: "big.bin", Size: 1024 * kib, LastModified: 1}); !errors.Is(err, storage.ErrStorageFull) {
		t.Errorf("err = %v", err)
	}
}

func testSplitOnlyWhenNeeded(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	f.twoAccounts(t, user)
	file := f.sendPieces(t, user, nil, "small.bin", pattern(700*kib))
	if file.Parts != 0 {
		t.Errorf("parts = %d", file.Parts)
	}
	// An account picked for the upload is used or refused, never split away from.
	b := f.connectionOf(t, user, file.ID)
	_, err := f.service.BeginUpload(f.ctx, user, BeginUploadInput{Name: "big.bin", Size: 1024 * kib, LastModified: 1, ConnectionID: &b})
	if !errors.Is(err, storage.ErrStorageFull) {
		t.Errorf("picked account: err = %v", err)
	}
}

func testSplitEncrypted(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	f.twoAccounts(t, user)
	vault := f.vault(t, user, "Vault")
	body := pattern(1024 * kib)
	file := f.sendPieces(t, user, &vault.ID, "secret.bin", body)
	if !file.Encrypted || file.Parts != 2 {
		t.Fatalf("file = %+v", file)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Fatal("the content doesn't match")
	}
	boundary := plainOffset(768 * kib)
	got := f.read(t, user, file.ID, &provider.ByteRange{Start: boundary - 100, End: boundary + 99})
	if !bytes.Equal(got, body[boundary-100:boundary+100]) {
		t.Error("a range across the parts doesn't match")
	}
	if parts := f.partsIn("b@gmail.com"); len(parts) != 1 {
		t.Errorf("b holds %+v", parts)
	}
}

func testSplitChanges(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	f.twoAccounts(t, user)
	folder := f.folder(t, user, nil, "Films")
	file := f.sendPieces(t, user, nil, "big.bin", pattern(1024*kib))

	if _, err := f.service.RenameFile(f.ctx, user, file.ID, "film.mkv"); err != nil {
		t.Fatalf("RenameFile: %v", err)
	}
	if _, err := f.service.MoveFile(f.ctx, user, file.ID, &folder.ID); err != nil {
		t.Fatalf("MoveFile: %v", err)
	}
	for email, name := range map[string]string{"a@gmail.com": "film.mkv (part 1 of 2)", "b@gmail.com": "film.mkv (part 2 of 2)"} {
		part, ok := f.partsIn(email)[name]
		if !ok {
			t.Errorf("%s holds %+v", email, f.partsIn(email))
			continue
		}
		if want := f.inDrive(t, email, "Films"); part.Parent != want.ID {
			t.Errorf("%s: the part isn't in Films", email)
		}
	}

	if err := f.service.TrashFile(f.ctx, user, file.ID, "203.0.113.7"); err != nil {
		t.Fatalf("TrashFile: %v", err)
	}
	if err := f.service.DeleteFile(f.ctx, user, file.ID, "203.0.113.7"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if a, b := f.objects("a@gmail.com"), f.objects("b@gmail.com"); a != 0 || b != 0 {
		t.Errorf("left behind: a %d, b %d", a, b)
	}
}

// copiedSplit uploads a 1 MiB file split across a and b, and copies its parts to c.
func (f *uploadFixture) copiedSplit(t *testing.T, user uuid.UUID) (a, b, c uuid.UUID, file File, body []byte) {
	t.Helper()
	a, b = f.twoAccounts(t, user)
	body = pattern(1024 * kib)
	file = f.sendPieces(t, user, nil, "big.bin", body)
	c = f.link(t, user, "c@gmail.com", 4096*kib)
	if got := f.keep(t, user, file.ID, true); !got.KeepCopy {
		t.Fatalf("file = %+v", got)
	}
	if run := f.runMoves(t); run.Copied != 2 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	return a, b, c, file, body
}

func testSplitCopies(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, _, c, file, _ := f.copiedSplit(t, user)
	if got := f.record(t, user, file.ID).CopiedParts; got != 2 {
		t.Errorf("copied parts = %d", got)
	}
	parts, err := f.service.store.FilePartsForOwner(f.ctx, user, file.ID)
	if err != nil {
		t.Fatalf("FilePartsForOwner: %v", err)
	}
	for _, part := range parts {
		if !part.copyConnectionID.Valid || part.copyConnectionID.UUID == part.ConnectionID || part.copyConnectionID.UUID != c {
			t.Errorf("part %d in %s has its copy in %v", part.Index, part.ConnectionID, part.copyConnectionID)
			continue
		}
		copied, err := f.account("c@gmail.com").Describe(f.ctx, part.copyObjectID)
		if err != nil {
			t.Fatalf("Describe: %v", err)
		}
		if copied.Properties[copyTag] != part.objectID || copied.Properties[partTag] == "" {
			t.Errorf("part %d's copy is tagged %v", part.Index, copied.Properties)
		}
	}
	if queue, err := f.service.ListTransfers(f.ctx, user); err != nil || queue.Uncopied != 0 {
		t.Errorf("uncopied = %d, %v", queue.Uncopied, err)
	}
	// Nothing more to do, and the parts stay where they are.
	if run := f.runMoves(t); run.Copied != 0 || run.Removed != 0 {
		t.Errorf("second run = %+v", run)
	}
	if na, nb := f.objects("a@gmail.com"), f.objects("b@gmail.com"); na != 1 || nb != 1 {
		t.Errorf("a %d, b %d", na, nb)
	}
}

func testSplitCopyRead(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, _, _, file, body := f.copiedSplit(t, user)
	f.only("b@gmail.com", func(p provider.Provider) provider.Provider { return unreadable{p} })
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
}

func testSplitCopyPromoted(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, b, c, file, body := f.copiedSplit(t, user)
	f.ageAll(t, "b@gmail.com")
	part := f.partsIn("b@gmail.com")["big.bin (part 2 of 2)"]
	if err := f.account("b@gmail.com").Delete(f.ctx, part.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if result := f.sync(t, user, b); result.Removed != 0 {
		t.Errorf("sync = %+v", result)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
	if problems := f.problems(t, user); len(problems) != 0 {
		t.Errorf("problems = %+v", problems)
	}
	if n := f.count(t, `SELECT count(*) FROM file_parts WHERE connection_id = $1`, c); n != 1 {
		t.Errorf("%d parts in c", n)
	}
	if got := f.record(t, user, file.ID).CopiedParts; got != 1 {
		t.Errorf("copied parts = %d", got)
	}
	// The part that was a copy stops saying so, and the next run copies it again.
	f.ageAll(t, "c@gmail.com")
	f.sync(t, user, c)
	promoted := f.partsIn("c@gmail.com")["big.bin (part 2 of 2)"]
	if got := f.tagOf(t, "c@gmail.com", promoted.ID, copyTag); got != "" {
		t.Errorf("the promoted part still says it's a copy of %q", got)
	}
	if run := f.runMoves(t); run.Copied != 1 {
		t.Errorf("run = %+v", run)
	}
}

func testSplitCopyKeptOnRemove(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, _, _, file, body := f.copiedSplit(t, user)
	if err := f.storage.Delete(f.ctx, user, a, "203.0.113.7"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if n := f.files(t, user); n != 1 {
		t.Fatalf("%d files", n)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
	if got := f.connectionOf(t, user, file.ID); got == a {
		t.Error("the file still points at the removed account")
	}
}

func testSplitCopyReleased(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, _, _, file, _ := f.copiedSplit(t, user)
	f.keep(t, user, file.ID, false)
	if run := f.runMoves(t); run.Removed != 2 {
		t.Fatalf("run = %+v", run)
	}
	if n := f.objects("c@gmail.com"); n != 0 {
		t.Errorf("c holds %d", n)
	}
	if got := f.record(t, user, file.ID).CopiedParts; got != 0 {
		t.Errorf("copied parts = %d", got)
	}

	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	if err := f.service.TrashFile(f.ctx, user, file.ID, "203.0.113.7"); err != nil {
		t.Fatalf("TrashFile: %v", err)
	}
	if err := f.service.DeleteFile(f.ctx, user, file.ID, "203.0.113.7"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	f.runMoves(t)
	for _, email := range []string{"a@gmail.com", "b@gmail.com", "c@gmail.com"} {
		if n := f.objects(email); n != 0 {
			t.Errorf("%s holds %d", email, n)
		}
	}
}

func testSplitCopyMoveOnto(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, b, c, file, body := f.copiedSplit(t, user)
	if _, err := f.service.EmptyConnection(f.ctx, user, b, "203.0.113.7"); err != nil {
		t.Fatalf("EmptyConnection: %v", err)
	}
	f.runMoves(t)
	if n := f.count(t, `SELECT count(*) FROM file_parts WHERE connection_id = $1 AND part_index = 1`, c); n != 1 {
		t.Fatal("part 1 didn't move to c")
	}
	if n := f.count(t, `SELECT count(*) FROM file_parts WHERE part_index = 1 AND copy_connection_id = $1`, c); n != 0 {
		t.Error("part 1 still has a copy in its own account")
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
}

func testSplitCopyRecovered(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b, c, _, body := f.copiedSplit(t, user)
	for _, email := range []string{"a@gmail.com", "b@gmail.com", "c@gmail.com"} {
		f.ageAll(t, email)
	}
	f.wipe(t, user)
	// The copies' account first: they wait for their file.
	for _, connection := range []uuid.UUID{c, a, b} {
		f.sync(t, user, connection)
	}
	if n := f.files(t, user); n != 1 {
		t.Fatalf("%d files", n)
	}
	file := f.recorded1(t, user)
	if file.Parts != 2 || file.CopiedParts != 2 || !file.KeepCopy {
		t.Errorf("file = %+v", file)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
}

func testSplitCopyStandsIn(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b, c, _, body := f.copiedSplit(t, user)
	part := f.partsIn("b@gmail.com")["big.bin (part 2 of 2)"]
	if err := f.account("b@gmail.com").Delete(f.ctx, part.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	for _, email := range []string{"a@gmail.com", "b@gmail.com", "c@gmail.com"} {
		f.ageAll(t, email)
	}
	f.wipe(t, user)
	for _, connection := range []uuid.UUID{a, b, c} {
		f.sync(t, user, connection)
	}
	if n := f.files(t, user); n != 0 {
		t.Fatalf("%d files before the wait", n)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE stray_copies SET found_at = now() - interval '25 hours'`); err != nil {
		t.Fatalf("age strays: %v", err)
	}
	f.sync(t, user, c)
	if n := f.files(t, user); n != 1 {
		t.Fatalf("%d files after the wait", n)
	}
	file := f.recorded1(t, user)
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
	// Part 1 carries on from its copy, and part 0's copy goes back with part 0.
	if file.CopiedParts != 1 {
		t.Errorf("copied parts = %d", file.CopiedParts)
	}
}

func testSplitRefusals(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, b := f.twoAccounts(t, user)
	f.allowLinks(t)
	file := f.sendPieces(t, user, nil, "big.bin", pattern(1024*kib))

	if _, err := f.service.ShareFile(f.ctx, user, file.ID, ShareInput{Role: "viewer"}, "203.0.113.7"); !errors.Is(err, ErrSplitFile) {
		t.Errorf("ShareFile: err = %v", err)
	}
	if _, err := f.service.TransferFiles(f.ctx, user, []uuid.UUID{file.ID}, b, "203.0.113.7"); !errors.Is(err, ErrSplitFile) {
		t.Errorf("TransferFiles: err = %v", err)
	}
	if _, err := f.service.Thumbnail(f.ctx, user, file.ID); err == nil {
		t.Error("a split file has a thumbnail")
	}
}

func testSplitEmpty(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b := f.twoAccounts(t, user)
	body := pattern(1024 * kib)
	file := f.sendPieces(t, user, nil, "big.bin", body)
	c := f.link(t, user, "c@gmail.com", 4096*kib)

	// Emptying a moves part 0, which is the file's own object.
	if result, err := f.service.EmptyConnection(f.ctx, user, a, "203.0.113.7"); err != nil || result.Queued != 1 {
		t.Fatalf("EmptyConnection(a) = %+v, %v", result, err)
	}
	if run := f.runMoves(t); run.Moved != 1 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.connectionOf(t, user, file.ID); got != c {
		t.Errorf("part 0 is in %s, want c", got)
	}
	// Emptying b moves the other part.
	if result, err := f.service.EmptyConnection(f.ctx, user, b, "203.0.113.7"); err != nil || result.Queued != 1 {
		t.Fatalf("EmptyConnection(b) = %+v, %v", result, err)
	}
	if run := f.runMoves(t); run.Moved != 1 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	f.runMoves(t)
	if na, nb, nc := f.objects("a@gmail.com"), f.objects("b@gmail.com"), f.objects("c@gmail.com"); na != 0 || nb != 0 || nc != 2 {
		t.Errorf("objects: a %d, b %d, c %d", na, nb, nc)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match after moving")
	}
	if got := f.record(t, user, file.ID).Parts; got != 2 {
		t.Errorf("parts = %d", got)
	}
}

func testSplitSyncReassembles(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b := f.twoAccounts(t, user)
	folder := f.folder(t, user, nil, "Films")
	body := pattern(1024 * kib)
	f.sendPieces(t, user, &folder.ID, "big.bin", body)
	f.ageAll(t, "a@gmail.com")
	f.ageAll(t, "b@gmail.com")
	f.wipe(t, user)

	// One part isn't a file yet.
	f.sync(t, user, a)
	if n := f.files(t, user); n != 0 {
		t.Fatalf("%d files after one part", n)
	}
	f.sync(t, user, b)
	if n := f.files(t, user); n != 1 {
		t.Fatalf("%d files after both parts", n)
	}
	file := f.recorded1(t, user)
	if file.Name != "big.bin" || file.Parts != 2 || file.FolderID == nil {
		t.Errorf("file = %+v", file)
	}
	if got := f.read(t, user, file.ID, nil); !bytes.Equal(got, body) {
		t.Error("the content doesn't match")
	}
	if n := f.count(t, `SELECT count(*) FROM stray_parts`); n != 0 {
		t.Errorf("%d strays left", n)
	}
	// Syncing again changes nothing.
	f.sync(t, user, a)
	f.sync(t, user, b)
	if n := f.files(t, user); n != 1 {
		t.Errorf("%d files after syncing again", n)
	}
}

// recorded1 is a user's only file.
func (f *uploadFixture) recorded1(t *testing.T, userID uuid.UUID) File {
	t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `SELECT id FROM files WHERE user_id = $1`, userID).Scan(&id); err != nil {
		t.Fatalf("find file: %v", err)
	}
	return f.record(t, userID, id).File
}

func testSplitPartGone(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, b := f.twoAccounts(t, user)
	f.sendPieces(t, user, nil, "big.bin", pattern(1024*kib))
	f.ageAll(t, "a@gmail.com")
	f.ageAll(t, "b@gmail.com")
	part := f.partsIn("b@gmail.com")["big.bin (part 2 of 2)"]
	if err := f.account("b@gmail.com").Delete(f.ctx, part.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if result := f.sync(t, user, b); result.Removed != 1 {
		t.Errorf("result = %+v", result)
	}
	if n := f.files(t, user); n != 0 {
		t.Errorf("%d files left", n)
	}
	problems := f.problems(t, user)
	if len(problems) != 1 || problems[0].Kind != ProblemMissing || problems[0].Name != "big.bin" {
		t.Errorf("problems = %+v", problems)
	}
}

func testSplitAccountRemoved(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b := f.twoAccounts(t, user)
	whole := f.putIn(t, user, a, nil, "whole.txt", "hello")
	f.sendPieces(t, user, nil, "big.bin", pattern(1024*kib))
	if err := f.storage.Delete(f.ctx, user, b, "203.0.113.7"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if n := f.files(t, user); n != 1 {
		t.Fatalf("%d files left", n)
	}
	if got := f.contentOf(t, user, whole.ID); got != "hello" {
		t.Errorf("content = %q", got)
	}
	if n := f.count(t, `SELECT count(*) FROM file_parts`); n != 0 {
		t.Errorf("%d parts left", n)
	}
}

func testSplitCancel(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	f.twoAccounts(t, user)
	body := pattern(1024 * kib)
	session := f.begin(t, user, int64(len(body)))
	session = f.put(t, user, session.ID, 0, string(body))
	if session.Received != 768*kib {
		t.Fatalf("received = %d", session.Received)
	}
	if err := f.service.CancelUpload(f.ctx, user, session.ID); err != nil {
		t.Fatalf("CancelUpload: %v", err)
	}
	if n := f.count(t, `SELECT count(*) FROM pending_removals`); n != 1 {
		t.Fatalf("%d removals noted", n)
	}
	if n := f.account("b@gmail.com").OpenSessions(); n != 0 {
		t.Errorf("b has %d sessions open", n)
	}
	f.runMoves(t)
	if na := f.objects("a@gmail.com"); na != 0 {
		t.Errorf("a still holds %d", na)
	}
}

func TestParsePartTag(t *testing.T) {
	id := uuid.New()
	info, ok := parsePartTag(partTags(id, 1, 3, 512, 1024))
	if !ok || info.splitID != id || info.index != 1 || info.count != 3 || info.offset != 512 || info.total != 1024 {
		t.Fatalf("round trip = %+v, %v", info, ok)
	}
	for _, tag := range []string{
		id.String() + "/0/4294967297/0/10", // a count past 32 bits
		id.String() + "/4294967296/4294967297/0/10",
		id.String() + "/2/2/0/10",  // index past the count
		id.String() + "/0/2/10/10", // offset past the end
		id.String() + "/-1/2/0/10",
		id.String() + "/0/2/0",
		"not-a-uuid/0/2/0/10",
	} {
		if _, ok := parsePartTag(map[string]string{partTag: tag}); ok {
			t.Errorf("parsePartTag(%q) was accepted", tag)
		}
	}
}
