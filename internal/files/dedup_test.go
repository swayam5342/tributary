package files

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
	"github.com/swayam5342/tributary/internal/provider"
)

// unread fails the test if an upload reads its body.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read, but a match should have answered first")
	return 0, errors.New("read")
}

func TestSkipDuplicates(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE users, settings, audit_events CASCADE`); err != nil {
		t.Fatalf("reset database: %v", err)
	}
	f := newFixture(pool)
	a := f.account(t)
	skip := func(folder *uuid.UUID, body string) UploadInput {
		in := upload(a, folder, "again.txt", body)
		in.SkipDuplicate = true
		return in
	}
	send := func(in UploadInput) (File, bool) {
		t.Helper()
		file, created, err := f.service.Upload(ctx, a.id, in)
		if err != nil {
			t.Fatalf("Upload: %v", err)
		}
		return file, created
	}

	original := f.put(t, a, nil, "hello.txt")

	// After streaming, with the server's own hash: the new object is deleted.
	if got, created := send(skip(nil, "hello")); created || got.ID != original.ID {
		t.Errorf("skip = %v, created %v, want the original", got.ID, created)
	}
	if n := f.objects(t, a.connection); n != 1 {
		t.Errorf("objects = %d, want 1: the skipped upload's object stays", n)
	}

	// Before reading, from the client's hash.
	in := skip(nil, "hello")
	in.MD5, in.Body = md5Hex([]byte("hello")), unread{t}
	if got, created := send(in); created || got.ID != original.ID {
		t.Errorf("md5 skip = %v, created %v, want the original", got.ID, created)
	}

	// A wrong claim only misses the early check; the server's own hash still matches.
	in = skip(nil, "hello")
	in.MD5 = md5Hex([]byte("something else"))
	if got, created := send(in); created || got.ID != original.ID {
		t.Errorf("wrong md5 = %v, created %v, want the original", got.ID, created)
	}

	if _, created := send(skip(nil, "different")); !created {
		t.Error("new content wasn't stored")
	}
	if _, created := send(upload(a, nil, "copy.txt", "hello")); !created {
		t.Error("without skip, a copy wasn't stored")
	}
	for range 2 {
		if _, created := send(skip(nil, "")); !created {
			t.Error("an empty file matched another: they all share a hash")
		}
	}

	// Only inside the folder asked about.
	inner := f.folder(t, a, nil, "Inner")
	other := f.folder(t, a, nil, "Other")
	kept := f.put(t, a, &inner.ID, "kept.txt")
	if _, err := pool.Exec(ctx, `UPDATE files SET content_hash = 'x' WHERE id <> $1`, kept.ID); err != nil {
		t.Fatal(err)
	}
	in = skip(&other.ID, "hello")
	in.Within = &other.ID
	if _, created := send(in); !created {
		t.Error("matched a file outside the folder asked about")
	}
	in = skip(&inner.ID, "hello")
	in.Within = &inner.ID
	if got, created := send(in); created || got.ID != kept.ID {
		t.Errorf("inside = %v, created %v, want %v", got.ID, created, kept.ID)
	}

	// Trashed files don't count.
	if _, err := pool.Exec(ctx, `UPDATE files SET content_hash = 'x'`); err != nil {
		t.Fatal(err)
	}
	gone := f.put(t, a, nil, "gone.txt")
	if err := f.service.TrashFile(ctx, a.id, gone.ID, ""); err != nil {
		t.Fatalf("TrashFile: %v", err)
	}
	if _, created := send(skip(nil, "hello")); !created {
		t.Error("matched a file in the trash")
	}

	// Nor files whose hash may not say what they hold, because a skip deletes the new
	// upload: added files, whose hash doesn't follow a change, and files with a problem.
	for _, mark := range []string{
		`UPDATE files SET external = true WHERE id = $1`,
		`INSERT INTO file_problems (user_id, file_id, connection_id, name, size, kind)
		 SELECT user_id, id, connection_id, name, size, 'changed' FROM files WHERE id = $1`,
		`INSERT INTO file_problems (user_id, file_id, connection_id, name, size, kind)
		 SELECT user_id, id, connection_id, name, size, 'damaged' FROM files WHERE id = $1`,
	} {
		if _, err := pool.Exec(ctx, `UPDATE files SET content_hash = 'x'`); err != nil {
			t.Fatal(err)
		}
		suspect := f.put(t, a, nil, "suspect.txt")
		if _, err := pool.Exec(ctx, mark, suspect.ID); err != nil {
			t.Fatal(err)
		}
		if _, created := send(skip(nil, "hello")); !created {
			t.Errorf("matched a file marked by %q", mark)
		}
	}

	// An object that can't be deleted is kept and recorded, or a sync would bring it back.
	before := f.objects(t, a.connection)
	f.providers.forConnection(a.connection).setDeleteErr(errors.New("down"))
	if _, created := send(skip(nil, "hello")); !created {
		t.Error("a skipped upload whose object couldn't be deleted wasn't recorded")
	}
	f.providers.forConnection(a.connection).setDeleteErr(nil)
	if n := f.objects(t, a.connection); n != before+1 {
		t.Errorf("objects = %d, want %d", n, before+1)
	}

	// An object already gone is as good as deleted: no record for nothing.
	f.providers.forConnection(a.connection).setDeleteErr(provider.ErrObjectNotFound)
	if _, created := send(skip(nil, "hello")); created {
		t.Error("a skipped upload whose object was already gone was recorded")
	}
	f.providers.forConnection(a.connection).setDeleteErr(nil)

	// An upload saving the same content at the same moment holds the lock: this one
	// waits for it, then finds what it saved instead of saving a second.
	hash := md5Hex([]byte("raced"))
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	held := NewStore(tx)
	if err := held.LockContentHash(ctx, a.id, hash); err != nil {
		t.Fatal(err)
	}
	first, err := held.CreateFile(ctx, a.id, fileRecord{
		File:     File{ConnectionID: a.connection, Name: "first.txt", Size: 5, ContentType: "text/plain"},
		objectID: "saved-first", contentHash: hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		file    File
		created bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		file, created, err := f.service.Upload(ctx, a.id, skip(nil, "raced"))
		done <- result{file, created, err}
	}()
	waiting := func() bool {
		return f.count(t, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`) > 0
	}
	for deadline := time.Now().Add(10 * time.Second); !waiting(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the upload never waited for the lock")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.created || got.file.ID != first.ID {
		t.Errorf("raced upload = %v, created %v, err %v; want the file saved first", got.file.ID, got.created, got.err)
	}
}

func testHandlerSkipDuplicates(t *testing.T, s *server) {
	c := s.client(t)
	original := c.upload("hello.txt", "text/plain", "hello")
	sum := md5Hex([]byte("hello"))
	send := func(query url.Values, body string) *httptest.ResponseRecorder {
		query.Set("name", "again.txt")
		query.Set("connection_id", c.a.connection.String())
		return c.request(http.MethodPost, "/api/v1/files?"+query.Encode(), strings.NewReader(body), nil)
	}

	for _, query := range []url.Values{
		{"on_duplicate": {"skip"}},
		{"on_duplicate": {"skip"}, "md5": {strings.ToUpper(sum)}},
	} {
		rec := send(query, "hello")
		wantStatus(t, rec, http.StatusOK)
		if got := decode[apigen.File](t, rec); got.Id != original.Id {
			t.Errorf("%v answered %v, want the original", query, got.Id)
		}
	}
	wantStatus(t, send(url.Values{"on_duplicate": {"keep"}}, "hello"), http.StatusCreated)
	wantStatus(t, send(url.Values{"on_duplicate": {"skip"}}, "new"), http.StatusCreated)
	for _, query := range []url.Values{
		{"md5": {sum}},
		{"on_duplicate": {"skip"}, "md5": {"abc"}},
		{"on_duplicate": {"skip"}, "md5": {strings.Repeat("g", 32)}},
		{"on_duplicate": {"maybe"}},
	} {
		wantError(t, send(query, "hello"), http.StatusBadRequest, codeInvalidUpload)
	}

	match := func(c *client, query string) apigen.FileList {
		t.Helper()
		rec := c.json(http.MethodGet, "/api/v1/files/match?"+query, nil)
		wantStatus(t, rec, http.StatusOK)
		return decode[apigen.FileList](t, rec)
	}
	if got := match(c, "md5="+sum+"&size=5"); len(got.Files) != 2 || got.Files[0].Id != original.Id {
		t.Errorf("match = %+v, want the original first, then the kept copy", got.Files)
	}
	if got := match(c, "md5="+sum+"&size=6"); len(got.Files) != 0 {
		t.Errorf("a different size matched: %+v", got.Files)
	}
	if got := match(s.client(t), "md5="+sum+"&size=5"); len(got.Files) != 0 {
		t.Errorf("another user's files matched: %+v", got.Files)
	}
	for _, query := range []string{"", "md5=" + sum, "size=5", "md5=xyz&size=5", "md5=" + sum + "&size=-1", "md5=" + sum + "&size=big"} {
		wantError(t, c.json(http.MethodGet, "/api/v1/files/match?"+query, nil), http.StatusBadRequest, httpx.CodeBadRequest)
	}

	// A key limited to a folder never gets back a file from outside it.
	root := c.folder("Scripts", nil)
	c.upload("outside.txt", "text/plain", "outside only")
	scopes := httpx.ScopeFilesRead + "," + httpx.ScopeFilesWrite + "@" + root.Id.String()
	outside := url.Values{"name": {"x.txt"}, "on_duplicate": {"skip"}, "md5": {md5Hex([]byte("outside only"))}}
	rec := c.keyRequest(http.MethodPost, "/api/v1/files?"+outside.Encode(), scopes, strings.NewReader("outside only"))
	wantStatus(t, rec, http.StatusCreated)
	if made := decode[apigen.File](t, rec); made.FolderId == nil || *made.FolderId != root.Id {
		t.Errorf("stored in %v, want the key's folder", made.FolderId)
	}
	// A skip answers with a file that's there, so a write-only key can't.
	rec = c.keyRequest(http.MethodPost, "/api/v1/files?"+outside.Encode(), httpx.ScopeFilesWrite, strings.NewReader("outside only"))
	wantError(t, rec, http.StatusForbidden, httpx.CodeForbidden)
	rec = c.keyRequest(http.MethodGet, "/api/v1/files/match?md5="+sum+"&size=5", scopes, nil)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[apigen.FileList](t, rec); len(got.Files) != 0 {
		t.Errorf("a limited key matched files outside its folder: %+v", got.Files)
	}
}
