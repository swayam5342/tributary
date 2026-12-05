package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/provider"
)

func (f *uploadFixture) keep(t *testing.T, userID, id uuid.UUID, keep bool) File {
	t.Helper()
	file, err := f.service.SetFileKeepCopy(f.ctx, userID, id, keep)
	if err != nil {
		t.Fatalf("SetFileKeepCopy: %v", err)
	}
	return file
}

func (f *uploadFixture) keepFolder(t *testing.T, userID, id uuid.UUID) {
	t.Helper()
	if _, err := f.service.SetFolderKeepCopy(f.ctx, userID, id, true); err != nil {
		t.Fatalf("SetFolderKeepCopy: %v", err)
	}
}

// copyAt says which account holds a file's copy, if any.
func (f *uploadFixture) copyAt(t *testing.T, userID, id uuid.UUID) *uuid.UUID {
	t.Helper()
	return f.record(t, userID, id).CopyConnectionID
}

// unreadable is an account that can't hand out bytes.
type unreadable struct{ provider.Provider }

func (unreadable) Get(context.Context, string, *provider.ByteRange) (io.ReadCloser, error) {
	return nil, errors.New("backend error")
}

func (unreadable) Thumbnail(context.Context, string) (provider.Thumbnail, error) {
	return provider.Thumbnail{}, errors.New("backend error")
}

func TestCopies(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	tests := []struct {
		name string
		run  func(*testing.T, *uploadFixture)
	}{
		{"a marked file is copied to another account", testCopyMade},
		{"a marked folder copies what's below it, including new files", testCopyFolder},
		{"unmarking deletes the copy", testCopyReleased},
		{"with one account nothing is queued", testCopyOneAccount},
		{"an added file can't be marked", testCopyRefusesExternal},
		{"reads fall back to the copy", testCopyReadFallback},
		{"an encrypted file reads from its copy", testCopyEncryptedFallback},
		{"a sync doesn't import copies", testCopySyncIgnores},
		{"a copy deleted in Drive is made again", testCopyGoneRemade},
		{"a file gone from its account carries on from the copy", testCopyPromotedBySync},
		{"removing an account keeps files that have copies", testCopyPromotedOnRemove},
		{"deleting forever takes the copy too", testCopyDestroyed},
		{"moving onto the copy's account makes a new copy", testCopyMoveOntoCopy},
		{"a move takes the place of a waiting copy", testCopyReplacedByMove},
		{"users can't mark each other's files", testCopyIsolation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, `TRUNCATE users, settings, audit_events CASCADE`); err != nil {
				t.Fatalf("reset database: %v", err)
			}
			f := newUploadFixture(t, pool)
			f.service.transferWait = time.Millisecond
			tt.run(t, f)
		})
	}
}

func testCopyMade(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	folder := f.folder(t, user, nil, "Trip")
	file := f.putIn(t, user, a, &folder.ID, "a.txt", "hello")
	if got := f.keep(t, user, file.ID, true); !got.KeepCopy {
		t.Fatalf("file = %+v", got)
	}
	queue, err := f.service.ListTransfers(f.ctx, user)
	if err != nil || queue.Uncopied != 1 {
		t.Fatalf("uncopied = %d, %v", queue.Uncopied, err)
	}
	if run := f.runMoves(t); run.Copied != 1 || run.Moved != 0 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.connectionOf(t, user, file.ID); got != a {
		t.Errorf("the file moved to %s", got)
	}
	if got := f.copyAt(t, user, file.ID); got == nil || *got != b {
		t.Errorf("copy = %v, want b", got)
	}
	placed := f.inDrive(t, "b@gmail.com", "a.txt")
	if want := f.inDrive(t, "b@gmail.com", "Trip"); placed.Parent != want.ID {
		t.Errorf("parent = %q, want the Trip folder in b", placed.Parent)
	}
	if got := f.objects("a@gmail.com"); got != 1 {
		t.Errorf("a holds %d", got)
	}
	// A run with nothing to do changes nothing.
	if run := f.runMoves(t); run.Copied != 0 || run.Removed != 0 {
		t.Errorf("second run = %+v", run)
	}
	if queue, _ := f.service.ListTransfers(f.ctx, user); queue.Uncopied != 0 {
		t.Errorf("uncopied = %d", queue.Uncopied)
	}
}

func testCopyFolder(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	f.link(t, user, "b@gmail.com", 1<<30)
	top := f.folder(t, user, nil, "Top")
	inner := f.folder(t, user, &top.ID, "Inner")
	f.putIn(t, user, a, &inner.ID, "old.txt", "old")
	f.putIn(t, user, a, nil, "outside.txt", "no")
	f.keepFolder(t, user, top.ID)
	contents := f.list(t, user, &inner.ID)
	if !contents.KeepsCopies {
		t.Error("an inner folder doesn't say it keeps copies")
	}
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	f.putIn(t, user, a, &inner.ID, "new.txt", "new")
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.objects("b@gmail.com"); got != 2 {
		t.Errorf("b holds %d copies", got)
	}
}

func (f *uploadFixture) list(t *testing.T, userID uuid.UUID, folder *uuid.UUID) Contents {
	t.Helper()
	contents, err := f.service.List(f.ctx, userID, folder)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return contents
}

func testCopyReleased(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	f.keep(t, user, file.ID, false)
	if run := f.runMoves(t); run.Removed != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.objects("b@gmail.com"); got != 0 {
		t.Errorf("b still holds %d", got)
	}
	if got := f.copyAt(t, user, file.ID); got != nil {
		t.Errorf("copy = %v", got)
	}
	if got := f.contentOf(t, user, file.ID); got != "hello" {
		t.Errorf("content = %q", got)
	}
}

func testCopyOneAccount(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	if run := f.runMoves(t); run.Copied != 0 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.count(t, `SELECT count(*) FROM file_transfers`); got != 0 {
		t.Errorf("%d transfers queued", got)
	}
	// It's made once there's somewhere to put it.
	f.link(t, user, "b@gmail.com", 1<<30)
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
}

func testCopyRefusesExternal(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	id, _ := f.addedFile(t, user, a)
	if _, err := f.service.SetFileKeepCopy(f.ctx, user, id, true); !errors.Is(err, ErrExternalFile) {
		t.Errorf("err = %v", err)
	}
}

func testCopyReadFallback(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	f.only("a@gmail.com", func(p provider.Provider) provider.Provider { return unreadable{p} })
	if got := f.contentOf(t, user, file.ID); got != "hello" {
		t.Errorf("content = %q", got)
	}
	if _, err := f.service.Thumbnail(f.ctx, user, file.ID); err != nil && !errors.Is(err, provider.ErrNoThumbnail) {
		t.Errorf("Thumbnail: %v", err)
	}
	// Without a copy, the failure is reported as it was.
	f.wrap = nil
	other := f.putIn(t, user, a, nil, "b.txt", "bye")
	f.only("a@gmail.com", func(p provider.Provider) provider.Provider { return unreadable{p} })
	if _, err := f.service.Open(f.ctx, user, other.ID, nil); !errors.Is(err, ErrProviderFailed) {
		t.Errorf("err = %v", err)
	}
}

func testCopyEncryptedFallback(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	f.link(t, user, "b@gmail.com", 1<<30)
	vault := f.vault(t, user, "Vault")
	f.keepFolder(t, user, vault.ID)
	body := bytes.Repeat([]byte("secret "), 1000)
	file := f.sendAll(t, user, &vault.ID, "s.txt", "text/plain", body)
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	email := "a@gmail.com"
	if f.connectionOf(t, user, file.ID) != a {
		email = "b@gmail.com"
	}
	f.only(email, func(p provider.Provider) provider.Provider { return unreadable{p} })
	if got := f.read(t, user, file.ID, &provider.ByteRange{Start: 7, End: 12}); string(got) != "secret" {
		t.Errorf("range = %q", got)
	}
}

func testCopySyncIgnores(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	f.ageAll(t, "b@gmail.com")
	if result := f.sync(t, user, b); result.Added != 0 || result.Removed != 0 {
		t.Errorf("result = %+v", result)
	}
	if got := f.files(t, user); got != 1 {
		t.Errorf("%d files", got)
	}
}

func testCopyGoneRemade(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	copied := f.inDrive(t, "b@gmail.com", "a.txt")
	if err := f.account("b@gmail.com").Delete(f.ctx, copied.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	f.sync(t, user, b)
	if got := f.copyAt(t, user, file.ID); got != nil {
		t.Fatalf("copy = %v, still remembered", got)
	}
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.files(t, user); got != 1 {
		t.Errorf("%d files", got)
	}
}

func testCopyPromotedBySync(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	if err := f.account("a@gmail.com").Delete(f.ctx, f.objectID(t, user, file.ID)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	f.sync(t, user, a)
	if got := f.connectionOf(t, user, file.ID); got != b {
		t.Fatalf("connection = %s, want b", got)
	}
	if got := f.contentOf(t, user, file.ID); got != "hello" {
		t.Errorf("content = %q", got)
	}
	if problems := f.problems(t, user); len(problems) != 0 {
		t.Errorf("problems = %+v", problems)
	}
	// It wants a copy again, and gets one back in a.
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.copyAt(t, user, file.ID); got == nil || *got != a {
		t.Errorf("copy = %v, want a", got)
	}
}

func testCopyPromotedOnRemove(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	kept := f.putIn(t, user, a, nil, "kept.txt", "hello")
	f.putIn(t, user, a, nil, "lost.txt", "bye")
	onB := f.putIn(t, user, b, nil, "b.txt", "bee")
	f.keep(t, user, kept.ID, true)
	f.keep(t, user, onB.ID, true)
	if run := f.runMoves(t); run.Copied != 2 {
		t.Fatalf("run = %+v", run)
	}
	if err := f.storage.Delete(f.ctx, user, a, "203.0.113.7"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := f.files(t, user); got != 2 {
		t.Errorf("%d files, want the kept one and b's", got)
	}
	if got := f.connectionOf(t, user, kept.ID); got != b {
		t.Errorf("connection = %s, want b", got)
	}
	if got := f.contentOf(t, user, kept.ID); got != "hello" {
		t.Errorf("content = %q", got)
	}
	if got := f.copyAt(t, user, onB.ID); got != nil {
		t.Errorf("b's file still has a copy in the removed account: %v", got)
	}
}

func testCopyDestroyed(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	if err := f.service.TrashFile(f.ctx, user, file.ID, ""); err != nil {
		t.Fatalf("TrashFile: %v", err)
	}
	if err := f.service.DeleteFile(f.ctx, user, file.ID, ""); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if run := f.runMoves(t); run.Removed != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.objects("a@gmail.com") + f.objects("b@gmail.com"); got != 0 {
		t.Errorf("%d objects left", got)
	}
}

func testCopyMoveOntoCopy(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	f.runMoves(t)
	f.queue(t, user, b, file.ID)
	if run := f.runMoves(t); run.Moved != 1 || run.Removed != 2 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.copyAt(t, user, file.ID); got != nil {
		t.Fatalf("copy = %v, still in b with the file", got)
	}
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.copyAt(t, user, file.ID); got == nil || *got != a {
		t.Errorf("copy = %v, want a", got)
	}
	if a, b := f.objects("a@gmail.com"), f.objects("b@gmail.com"); a != 1 || b != 1 {
		t.Errorf("a holds %d, b holds %d", a, b)
	}
}

func testCopyReplacedByMove(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	b := f.link(t, user, "b@gmail.com", 1<<30)
	file := f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	if err := f.service.planCopies(f.ctx); err != nil {
		t.Fatalf("planCopies: %v", err)
	}
	if got := f.queue(t, user, b, file.ID); got.Queued != 1 {
		t.Fatalf("result = %+v", got)
	}
	if got := f.count(t, `SELECT count(*) FROM file_transfers WHERE kind = 'move'`); got != 1 {
		t.Fatalf("%d moves", got)
	}
	if run := f.runMoves(t); run.Moved != 1 || run.Copied != 0 {
		t.Fatalf("run = %+v", run)
	}
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	if got := f.copyAt(t, user, file.ID); got == nil || *got != a {
		t.Errorf("copy = %v, want a", got)
	}
}

func testCopyIsolation(t *testing.T, f *uploadFixture) {
	owner := f.user(t)
	a := f.link(t, owner, "a@gmail.com", 1<<30)
	file := f.putIn(t, owner, a, nil, "a.txt", "hello")
	folder := f.folder(t, owner, nil, "Mine")
	other := f.user(t)
	if _, err := f.service.SetFileKeepCopy(f.ctx, other, file.ID, true); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("file err = %v", err)
	}
	if _, err := f.service.SetFolderKeepCopy(f.ctx, other, folder.ID, true); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("folder err = %v", err)
	}
	if got := f.record(t, owner, file.ID); got.KeepCopy {
		t.Error("the other user marked it")
	}
}
