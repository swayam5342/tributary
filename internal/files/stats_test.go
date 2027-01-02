package files

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/db"
	"github.com/swayam5342/tributary/internal/db/dbtest"
	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
)

func TestStats(t *testing.T) {
	pool := dbtest.Start(t)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	f := newUploadFixture(t, pool)
	user := f.user(t)
	f.link(t, user, "a@gmail.com", 1<<30)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	photo := f.putTyped(t, user, "image/png", "123")
	video := f.putTyped(t, user, "video/mp4", "12345")
	other := f.putTyped(t, user, "application/zip", "1234567")
	lastWeek := f.putTyped(t, user, "application/pdf", "12")
	exec(`UPDATE files SET created_at = now() - interval '3 days' WHERE id = $1`, lastWeek.ID)
	old := f.putTyped(t, user, "text/plain", "1")
	exec(`UPDATE files SET created_at = now() - interval '30 days' WHERE id = $1`, old.ID)
	trashed := f.putTyped(t, user, "image/gif", "12345678")
	exec(`UPDATE files SET trashed_at = now() WHERE id = $1`, trashed.ID)

	// Only the top folder is marked, and the file two levels down is trash all the same.
	top, below := uuid.New(), uuid.New()
	exec(`INSERT INTO folders (id, user_id, name, trashed_at) VALUES ($1, $2, 'top', now())`, top, user)
	exec(`INSERT INTO folders (id, user_id, parent_id, name) VALUES ($1, $2, $3, 'below')`, below, user, top)
	inside := f.putTyped(t, user, "image/png", "1234")
	exec(`UPDATE files SET folder_id = $1 WHERE id = $2`, below, inside.ID)

	exec(`INSERT INTO file_shares (file_id, user_id, role) VALUES ($1, $2, 'viewer')`, old.ID, user)
	exec(`INSERT INTO file_problems (user_id, file_id, connection_id, name, size, kind)
		SELECT user_id, id, connection_id, name, size, 'damaged' FROM files WHERE id = $1`, old.ID)
	exec(`INSERT INTO upload_sessions (id, user_id, connection_id, name, content_type, size)
		SELECT $1, user_id, connection_id, 'big.bin', 'application/zip', 10 FROM files WHERE id = $2`, uuid.New(), old.ID)
	for id, status := range map[uuid.UUID]string{old.ID: "waiting", lastWeek.ID: "failed"} {
		exec(`INSERT INTO file_transfers (user_id, file_id, source_connection_id, target_connection_id, size, status)
			SELECT user_id, id, connection_id, connection_id, size, $2 FROM files WHERE id = $1`, id, status)
	}

	// Three live files and a trashed one share their content, so two are extra.
	exec(`UPDATE files SET content_hash = NULL WHERE user_id = $1`, user)
	exec(`UPDATE files SET content_hash = 'same', size = 2 WHERE id = ANY($1)`, []uuid.UUID{photo.ID, video.ID, lastWeek.ID, trashed.ID})
	// One whole copy, one split file fully copied, one only partly, and a copied file in the trash.
	exec(`UPDATE files SET copy_connection_id = connection_id, copy_object_id = id::text WHERE id = ANY($1)`, []uuid.UUID{old.ID, trashed.ID})
	exec(`UPDATE files SET parts = 2, copied_parts = 2 WHERE id = $1`, other.ID)
	exec(`UPDATE files SET parts = 2, copied_parts = 1 WHERE id = $1`, photo.ID)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(httpx.Deps{
		Logger:       logger,
		DB:           pool,
		PublicOrigin: testOrigin,
		Sessions:     sessions{},
		APIKeys:      keys{},
		Auth:         apigen.Unimplemented{},
		Admin:        apigen.Unimplemented{},
		Storage:      apigen.Unimplemented{},
		Files:        NewHandler(f.service, logger),
		Alerts:       apigen.Unimplemented{},
	})
	ask := func(method string, user uuid.UUID, scope string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/stats", nil)
		req.Header.Set("Authorization", "Bearer "+user.String()+":"+scope)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	rec := ask(http.MethodGet, user, httpx.ScopeStatsRead)
	wantStatus(t, rec, http.StatusOK)
	got := decode[apigen.Stats](t, rec)
	if len(got.Accounts) != 1 || !strings.Contains(got.Accounts[0].Name, "a@gmail.com") || got.Accounts[0].UsedBytes != nil || got.Accounts[0].Reachable != nil {
		t.Errorf("accounts = %+v, want one that hasn't been checked", got.Accounts)
	}
	got.Accounts = nil
	want := apigen.Stats{
		Files:             apigen.FileTotal{Count: 5, Bytes: 14},
		Photos:            apigen.FileTotal{Count: 1, Bytes: 2},
		Videos:            apigen.FileTotal{Count: 1, Bytes: 2},
		Documents:         apigen.FileTotal{Count: 2, Bytes: 3},
		Trash:             apigen.FileTotal{Count: 2, Bytes: 6},
		AddedLastDay:      apigen.FileTotal{Count: 3, Bytes: 11},
		AddedLastWeek:     apigen.FileTotal{Count: 4, Bytes: 13},
		Duplicates:        apigen.FileTotal{Count: 2, Bytes: 4},
		Copied:            apigen.FileTotal{Count: 2, Bytes: 8},
		UnfinishedUploads: 1, WaitingTransfers: 1, FailedTransfers: 1, Links: 1, Problems: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stats = %+v\nwant %+v", got, want)
	}

	exec(`UPDATE storage_connections SET used_bytes = 50, limit_bytes = 100, check_ok = false, checked_at = now() WHERE user_id = $1`, user)
	checked := decode[apigen.Stats](t, ask(http.MethodGet, user, httpx.ScopeStatsRead)).Accounts[0]
	if checked.UsedBytes == nil || *checked.UsedBytes != 50 || checked.LimitBytes == nil || *checked.LimitBytes != 100 ||
		checked.Reachable == nil || *checked.Reachable || checked.CheckedAt == nil {
		t.Errorf("checked account = %+v", checked)
	}

	theirs := decode[apigen.Stats](t, ask(http.MethodGet, f.user(t), httpx.ScopeStatsRead))
	if !reflect.DeepEqual(theirs, apigen.Stats{Accounts: []apigen.AccountStats{}}) {
		t.Errorf("a stranger sees %+v", theirs)
	}

	// The scope reads totals and nothing else, and no other scope reads them.
	for _, scope := range []string{httpx.ScopeFilesRead, httpx.ScopeFilesWrite, httpx.ScopeFilesEncryption} {
		wantStatus(t, ask(http.MethodGet, user, scope), http.StatusForbidden)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/files", nil)
	req.Header.Set("Authorization", "Bearer "+user.String()+":"+httpx.ScopeStatsRead)
	files := httptest.NewRecorder()
	router.ServeHTTP(files, req)
	wantStatus(t, files, http.StatusForbidden)
}
