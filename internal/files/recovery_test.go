package files

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/provider"
)

// ownFile is a file someone keeps in their own Drive, outside Tributary's folder, which
// the picker has let Tributary see.
func (f *uploadFixture) ownFile(t *testing.T, email, name string) string {
	t.Helper()
	account := f.account(email)
	object, err := account.Put(f.ctx, provider.Upload{Name: name, ContentType: "text/plain", Body: strings.NewReader("mine")})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := account.Move(f.ctx, object.ID, "my-drive"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	account.Age(longAgo)
	return object.ID
}

func (f *uploadFixture) tagOf(t *testing.T, email, objectID, key string) string {
	t.Helper()
	object, err := f.account(email).Describe(f.ctx, objectID)
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	return object.Properties[key]
}

func TestRecoveryTags(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	tests := []struct {
		name string
		run  func(*testing.T, *uploadFixture)
	}{
		{"an added file comes back after a lost database", testAddedFileRecovered},
		{"an added file removed from Tributary stays out", testAddedFileUntagged},
		{"an added file from before tags gets one", testAddedFileBackfilled},
		{"a copy goes back with its file", testCopyRecovered},
		{"a copy's tag follows its file's moves", testCopyTagFollowsMove},
		{"a copy whose file is gone becomes the file after a wait", testCopyOutlivesFile},
		{"a copy that became its file loses its tag", testPromotedCopyUntagged},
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

func testAddedFileRecovered(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	id := f.ownFile(t, "a@gmail.com", "mine.txt")
	if result := f.add(t, user, a, id); result.Added != 1 {
		t.Fatalf("result = %+v", result)
	}
	if got := f.tagOf(t, "a@gmail.com", id, addedTag); got == "" {
		t.Fatal("the added file isn't tagged")
	}
	f.wipe(t, user)
	if result := f.sync(t, user, a); result.Added != 1 {
		t.Fatalf("sync = %+v", result)
	}
	file := f.recorded1(t, user)
	if !file.External || file.Name != "mine.txt" || file.FolderID != nil {
		t.Errorf("file = %+v", file)
	}
	// Syncing again adds nothing more.
	if result := f.sync(t, user, a); result.Added != 0 {
		t.Errorf("second sync = %+v", result)
	}
}

func testAddedFileUntagged(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	id := f.ownFile(t, "a@gmail.com", "mine.txt")
	f.add(t, user, a, id)
	file := f.recorded1(t, user)
	if err := f.service.TrashFile(f.ctx, user, file.ID, "203.0.113.7"); err != nil {
		t.Fatalf("TrashFile: %v", err)
	}
	if err := f.service.DeleteFile(f.ctx, user, file.ID, "203.0.113.7"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if !f.stillInDrive(t, "a@gmail.com", id) {
		t.Fatal("someone's own file was deleted")
	}
	if got := f.tagOf(t, "a@gmail.com", id, addedTag); got != "" {
		t.Errorf("tag = %q", got)
	}
	if result := f.sync(t, user, a); result.Added != 0 {
		t.Errorf("sync brought it back: %+v", result)
	}
}

func testAddedFileBackfilled(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a := f.link(t, user, "a@gmail.com", 1<<30)
	id := f.ownFile(t, "a@gmail.com", "mine.txt")
	f.add(t, user, a, id)
	if err := f.account("a@gmail.com").Tag(f.ctx, id, addedTag, ""); err != nil {
		t.Fatalf("Tag: %v", err)
	}
	f.sync(t, user, a)
	if got := f.tagOf(t, "a@gmail.com", id, addedTag); got == "" {
		t.Error("a sync didn't tag it")
	}
}

// copied makes a file in a with a copy in b, old enough for a sync to judge.
func (f *uploadFixture) copied(t *testing.T, user uuid.UUID) (a, b uuid.UUID, file File) {
	t.Helper()
	a = f.link(t, user, "a@gmail.com", 1<<30)
	b = f.link(t, user, "b@gmail.com", 1<<30)
	file = f.putIn(t, user, a, nil, "a.txt", "hello")
	f.keep(t, user, file.ID, true)
	if run := f.runMoves(t); run.Copied != 1 {
		t.Fatalf("run = %+v", run)
	}
	f.ageAll(t, "a@gmail.com")
	f.ageAll(t, "b@gmail.com")
	return a, b, file
}

func testCopyRecovered(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b, file := f.copied(t, user)
	copyObject := f.record(t, user, file.ID).copyObjectID
	if got := f.tagOf(t, "b@gmail.com", copyObject, copyTag); got != f.objectID(t, user, file.ID) {
		t.Fatalf("copy tag = %q", got)
	}
	f.wipe(t, user)

	// The account with the copy comes back first, and the copy waits for its file.
	if result := f.sync(t, user, b); result.Added != 0 {
		t.Fatalf("sync b = %+v", result)
	}
	if result := f.sync(t, user, a); result.Added != 1 {
		t.Fatalf("sync a = %+v", result)
	}
	if n := f.files(t, user); n != 1 {
		t.Fatalf("%d files", n)
	}
	recovered := f.recorded1(t, user)
	if !recovered.KeepCopy || recovered.CopyConnectionID == nil || *recovered.CopyConnectionID != b {
		t.Errorf("file = %+v", recovered)
	}
	// It's wanted again, so the next run keeps it.
	if run := f.runMoves(t); run.Removed != 0 || run.Copied != 0 {
		t.Errorf("run = %+v", run)
	}
	if n := f.count(t, `SELECT count(*) FROM stray_copies`); n != 0 {
		t.Errorf("%d strays left", n)
	}
}

func testCopyTagFollowsMove(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, b, file := f.copied(t, user)
	c := f.link(t, user, "c@gmail.com", 1<<30)
	f.queue(t, user, c, file.ID)
	if run := f.runMoves(t); run.Moved != 1 {
		t.Fatalf("run = %+v", run)
	}
	moved := f.objectID(t, user, file.ID)
	f.sync(t, user, b)
	copyObject := f.record(t, user, file.ID).copyObjectID
	if got := f.tagOf(t, "b@gmail.com", copyObject, copyTag); got != moved {
		t.Errorf("copy tag = %q, want %q", got, moved)
	}
}

func testCopyOutlivesFile(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	_, b, file := f.copied(t, user)
	if err := f.account("a@gmail.com").Delete(f.ctx, f.objectID(t, user, file.ID)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	f.wipe(t, user)
	if result := f.sync(t, user, b); result.Added != 0 {
		t.Fatalf("first sync = %+v", result)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE stray_copies SET found_at = now() - interval '25 hours'`); err != nil {
		t.Fatalf("age strays: %v", err)
	}
	if result := f.sync(t, user, b); result.Added != 1 {
		t.Fatalf("sync after the wait = %+v", result)
	}
	if got := f.contentOf(t, user, f.recorded1(t, user).ID); got != "hello" {
		t.Errorf("content = %q", got)
	}
}

func testPromotedCopyUntagged(t *testing.T, f *uploadFixture) {
	user := f.user(t)
	a, b, file := f.copied(t, user)
	copyObject := f.record(t, user, file.ID).copyObjectID
	if err := f.storage.Delete(f.ctx, user, a, "203.0.113.7"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	f.sync(t, user, b)
	if got := f.tagOf(t, "b@gmail.com", copyObject, copyTag); got != "" {
		t.Errorf("copy tag = %q", got)
	}
}
