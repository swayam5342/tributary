package files

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
)

// keyFolderCase is a user with a folder a key is limited to, things inside it, and
// things outside it that the key must never reach.
type keyFolderCase struct {
	c              *client
	root           uuid.UUID
	inside         apigen.Folder
	insideFile     apigen.File
	outside        apigen.Folder
	outsideFile    apigen.File
	topFile        apigen.File
	trashedFile    apigen.File
	trashedFolder  apigen.Folder
	outsideUpload  apigen.UploadSession
	everythingElse []string
}

func newKeyFolderCase(t *testing.T, s *server) *keyFolderCase {
	t.Helper()
	c := s.client(t)
	k := &keyFolderCase{c: c}
	k.root = c.folder("Backups", nil).Id
	k.inside = c.folder("Inside", &k.root)
	k.insideFile = c.uploadTo(&k.inside.Id, "in.txt")
	k.outside = c.folder("Other", nil)
	k.outsideFile = c.uploadTo(&k.outside.Id, "out.txt")
	k.topFile = c.uploadTo(nil, "top.txt")
	k.trashedFile = c.uploadTo(&k.outside.Id, "gone.txt")
	wantStatus(t, c.json(http.MethodPost, "/api/v1/files/"+k.trashedFile.Id.String()+"/trash", nil), http.StatusNoContent)
	k.trashedFolder = c.folder("Old", nil)
	wantStatus(t, c.json(http.MethodPost, "/api/v1/folders/"+k.trashedFolder.Id.String()+"/trash", nil), http.StatusNoContent)
	// Straight into the database: this fixture's accounts can't start a chunked upload.
	k.outsideUpload = apigen.UploadSession{Id: uuid.New()}
	_, err := s.pool.Exec(s.ctx, `INSERT INTO upload_sessions (id, user_id, connection_id, folder_id, name, content_type, size)
		VALUES ($1, $2, $3, $4, 'big.bin', 'application/octet-stream', 10)`, k.outsideUpload.Id, c.a.id, c.a.connection, k.outside.Id)
	if err != nil {
		t.Fatalf("insert upload: %v", err)
	}
	for _, id := range []uuid.UUID{k.outside.Id, k.outsideFile.Id, k.topFile.Id, k.trashedFile.Id, k.trashedFolder.Id, k.outsideUpload.Id} {
		k.everythingElse = append(k.everythingElse, id.String())
	}
	return k
}

func (c *client) folder(name string, parent *uuid.UUID) apigen.Folder {
	c.t.Helper()
	rec := c.json(http.MethodPost, "/api/v1/folders", map[string]any{"name": name, "parent_id": parent})
	wantStatus(c.t, rec, http.StatusCreated)
	return decode[apigen.Folder](c.t, rec)
}

func (c *client) uploadTo(folder *uuid.UUID, name string) apigen.File {
	c.t.Helper()
	q := url.Values{"connection_id": {c.a.connection.String()}, "name": {name}}
	if folder != nil {
		q.Set("folder_id", folder.String())
	}
	rec := c.request(http.MethodPost, "/api/v1/files?"+q.Encode(), strings.NewReader("hello"), nil)
	wantStatus(c.t, rec, http.StatusCreated)
	return decode[apigen.File](c.t, rec)
}

// limited calls the server with a key that has every scope and is limited to root.
func (k *keyFolderCase) limited(method, target string, body any) *httptest.ResponseRecorder {
	k.c.t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
	default:
		encoded, err := json.Marshal(b)
		if err != nil {
			k.c.t.Fatalf("encode body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	scopes := httpx.ScopeFilesRead + "," + httpx.ScopeFilesWrite + "," + httpx.ScopeFilesEncryption + "," + httpx.ScopeStatsRead
	return k.c.keyRequest(method, target, scopes+"@"+k.root.String(), reader)
}

// keyAttempt is one request a limited key makes at something outside its folder. A list
// route answers, but mustn't show anything outside.
type keyAttempt struct {
	method, target string
	body           any
	list           bool
}

func testKeyFolderBoundary(t *testing.T, s *server) {
	k := newKeyFolderCase(t, s)
	file := func(id uuid.UUID, rest string) string { return "/api/v1/files/" + id.String() + rest }
	folder := func(id uuid.UUID, rest string) string { return "/api/v1/folders/" + id.String() + rest }
	upload := func(rest string) string { return "/api/v1/uploads/" + k.outsideUpload.Id.String() + rest }
	attempts := map[string][]keyAttempt{
		"GET /api/v1/files":                {{method: "GET", target: "/api/v1/files?folder_id=" + k.outside.Id.String()}},
		"POST /api/v1/files":               {{method: "POST", target: "/api/v1/files?name=x.txt&folder_id=" + k.outside.Id.String(), body: "x"}},
		"GET /api/v1/files/{id}":           {{method: "GET", target: file(k.outsideFile.Id, "")}, {method: "GET", target: file(k.topFile.Id, "")}},
		"PATCH /api/v1/files/{id}":         {{method: "PATCH", target: file(k.outsideFile.Id, ""), body: map[string]any{"name": "y.txt"}}},
		"GET /api/v1/files/{id}/content":   {{method: "GET", target: file(k.outsideFile.Id, "/content")}},
		"GET /api/v1/files/{id}/thumbnail": {{method: "GET", target: file(k.outsideFile.Id, "/thumbnail")}},
		"POST /api/v1/files/{id}/move": {
			{method: "POST", target: file(k.outsideFile.Id, "/move"), body: map[string]any{"folder_id": k.inside.Id}},
			{method: "POST", target: file(k.insideFile.Id, "/move"), body: map[string]any{"folder_id": k.outside.Id}},
		},
		"POST /api/v1/files/{id}/trash":   {{method: "POST", target: file(k.outsideFile.Id, "/trash")}},
		"POST /api/v1/files/{id}/restore": {{method: "POST", target: file(k.trashedFile.Id, "/restore")}},
		"POST /api/v1/folders":            {{method: "POST", target: "/api/v1/folders", body: map[string]any{"name": "n", "parent_id": k.outside.Id}}},
		"PATCH /api/v1/folders/{id}": {
			{method: "PATCH", target: folder(k.outside.Id, ""), body: map[string]any{"name": "n"}},
			{method: "PATCH", target: folder(k.root, ""), body: map[string]any{"name": "n"}},
		},
		"POST /api/v1/folders/{id}/move": {
			{method: "POST", target: folder(k.outside.Id, "/move"), body: map[string]any{"parent_id": k.inside.Id}},
			{method: "POST", target: folder(k.inside.Id, "/move"), body: map[string]any{"parent_id": k.outside.Id}},
			{method: "POST", target: folder(k.root, "/move"), body: map[string]any{"parent_id": k.inside.Id}},
		},
		"POST /api/v1/folders/{id}/trash": {
			{method: "POST", target: folder(k.outside.Id, "/trash")},
			{method: "POST", target: folder(k.root, "/trash")},
		},
		"POST /api/v1/folders/{id}/restore": {{method: "POST", target: folder(k.trashedFolder.Id, "/restore")}},
		"PUT /api/v1/folders/{id}/encryption": {
			{method: "PUT", target: folder(k.outside.Id, "/encryption"), body: map[string]any{"encrypted": true}},
			{method: "PUT", target: folder(k.root, "/encryption"), body: map[string]any{"encrypted": true}},
		},
		"GET /api/v1/trash":  {{method: "GET", target: "/api/v1/trash", list: true}},
		"GET /api/v1/search": {{method: "GET", target: "/api/v1/search?q=t", list: true}},
		// Every file in the case holds "hello", so only the key's folder may answer.
		"GET /api/v1/files/match":        {{method: "GET", target: "/api/v1/files/match?md5=5d41402abc4b2a76b9719d911017c592&size=5", list: true}},
		"GET /api/v1/uploads":            {{method: "GET", target: "/api/v1/uploads", list: true}},
		"POST /api/v1/uploads":           {{method: "POST", target: "/api/v1/uploads", body: map[string]any{"name": "x", "size": 1, "folder_id": k.outside.Id}}},
		"GET /api/v1/uploads/{id}":       {{method: "GET", target: upload("")}},
		"DELETE /api/v1/uploads/{id}":    {{method: "DELETE", target: upload("")}},
		"PUT /api/v1/uploads/{id}/chunk": {{method: "PUT", target: upload("/chunk?offset=0"), body: "0123456789"}},
	}
	// Totals cover the whole account, so there is no part of them a limited key may see.
	attempts["GET /api/v1/stats"] = []keyAttempt{{method: "GET", target: "/api/v1/stats"}}
	for _, route := range httpx.KeyRoutes() {
		tries, ok := attempts[route]
		if !ok {
			t.Errorf("%s: nothing tries this route from outside a key's folder. Check it in keyfolder.go and add it here.", route)
			continue
		}
		for _, try := range tries {
			rec := k.limited(try.method, try.target, try.body)
			if try.list {
				if rec.Code != http.StatusOK {
					t.Errorf("%s %s: status = %d, want 200", try.method, try.target, rec.Code)
				}
				for _, id := range k.everythingElse {
					if strings.Contains(rec.Body.String(), id) {
						t.Errorf("%s %s shows %s, which is outside the key's folder", try.method, try.target, id)
					}
				}
				continue
			}
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s: status = %d, want 404; body %s", try.method, try.target, rec.Code, rec.Body)
			}
		}
	}
	// Nothing outside changed, and the key's own folder is where it was.
	contents := decode[apigen.FolderContents](t, k.c.json(http.MethodGet, "/api/v1/files?folder_id="+k.outside.Id.String(), nil))
	if len(contents.Files) != 1 || contents.Files[0].Name != "out.txt" || contents.Encrypted {
		t.Errorf("outside folder = %+v", contents)
	}
	top := decode[apigen.FolderContents](t, k.c.json(http.MethodGet, "/api/v1/files", nil))
	if !slices.ContainsFunc(top.Folders, func(f apigen.Folder) bool { return f.Id == k.root && f.Name == "Backups" }) {
		t.Errorf("the key's folder moved or changed: %+v", top.Folders)
	}
}

func testKeyFolderInside(t *testing.T, s *server) {
	k := newKeyFolderCase(t, s)

	// No folder means the key's folder.
	contents := decode[apigen.FolderContents](t, k.limited(http.MethodGet, "/api/v1/files", nil))
	if len(contents.Path) != 0 || len(contents.Folders) != 1 || contents.Folders[0].Id != k.inside.Id {
		t.Errorf("top level = %+v", contents)
	}
	inside := decode[apigen.FolderContents](t, k.limited(http.MethodGet, "/api/v1/files?folder_id="+k.inside.Id.String(), nil))
	if len(inside.Path) != 1 || inside.Path[0].Id != k.inside.Id || len(inside.Files) != 1 {
		t.Errorf("inside = %+v, want a path that starts below the key's folder", inside)
	}

	rec := k.limited(http.MethodPost, "/api/v1/files?name=new.txt", "new")
	wantStatus(t, rec, http.StatusCreated)
	if made := decode[apigen.File](t, rec); made.FolderId == nil || *made.FolderId != k.root {
		t.Errorf("uploaded to %v, want the key's folder", made.FolderId)
	}
	rec = k.limited(http.MethodPost, "/api/v1/folders", map[string]any{"name": "Made"})
	wantStatus(t, rec, http.StatusCreated)
	if made := decode[apigen.Folder](t, rec); made.ParentId == nil || *made.ParentId != k.root {
		t.Errorf("folder made in %v, want the key's folder", made.ParentId)
	}
	rec = k.limited(http.MethodPost, "/api/v1/files/"+k.insideFile.Id.String()+"/move", map[string]any{"folder_id": nil})
	wantStatus(t, rec, http.StatusOK)
	if moved := decode[apigen.File](t, rec); moved.FolderId == nil || *moved.FolderId != k.root {
		t.Errorf("moved to %v, want the key's folder", moved.FolderId)
	}

	wantStatus(t, k.limited(http.MethodGet, "/api/v1/files/"+k.insideFile.Id.String()+"/content", nil), http.StatusOK)
	results := decode[apigen.SearchResults](t, k.limited(http.MethodGet, "/api/v1/search?q=in", nil))
	if !slices.ContainsFunc(results.Files, func(f apigen.File) bool { return f.Id == k.insideFile.Id }) {
		t.Errorf("search = %+v, want the file inside", results)
	}
	wantStatus(t, k.limited(http.MethodPut, "/api/v1/folders/"+k.inside.Id.String()+"/encryption", map[string]any{"encrypted": true}), http.StatusOK)
	wantStatus(t, k.limited(http.MethodPost, "/api/v1/files/"+k.insideFile.Id.String()+"/trash", nil), http.StatusNoContent)
	trash := decode[apigen.Trash](t, k.limited(http.MethodGet, "/api/v1/trash", nil))
	if len(trash.Files) != 1 || trash.Files[0].Id != k.insideFile.Id || len(trash.Folders) != 0 {
		t.Errorf("trash = %+v, want only the file trashed inside", trash)
	}
	wantStatus(t, k.limited(http.MethodPost, "/api/v1/files/"+k.insideFile.Id.String()+"/restore", nil), http.StatusNoContent)
}

func testKeyFolderTrashed(t *testing.T, s *server) {
	k := newKeyFolderCase(t, s)
	wantStatus(t, k.c.json(http.MethodPost, "/api/v1/folders/"+k.root.String()+"/trash", nil), http.StatusNoContent)
	for _, target := range []string{"/api/v1/files", "/api/v1/files/" + k.insideFile.Id.String(), "/api/v1/trash", "/api/v1/search?q=in"} {
		if rec := k.limited(http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 while the key's folder is in the trash", target, rec.Code)
		}
	}
	if rec := k.limited(http.MethodPost, "/api/v1/files?name=x.txt", "x"); rec.Code != http.StatusNotFound {
		t.Errorf("upload: status = %d, want 404", rec.Code)
	}
}

func testKeyFolderEdges(t *testing.T, s *server) {
	k := newKeyFolderCase(t, s)
	file := "/api/v1/files/" + k.insideFile.Id.String()
	folder := "/api/v1/folders/" + k.inside.Id.String()

	// A restore whose folder is trashed would land at the account's top level, outside.
	wantStatus(t, k.limited(http.MethodPost, file+"/trash", nil), http.StatusNoContent)
	wantStatus(t, k.limited(http.MethodPost, folder+"/trash", nil), http.StatusNoContent)
	wantStatus(t, k.limited(http.MethodPost, file+"/restore", nil), http.StatusConflict)
	wantStatus(t, k.limited(http.MethodPost, folder+"/restore", nil), http.StatusNoContent)
	wantStatus(t, k.limited(http.MethodPost, file+"/restore", nil), http.StatusNoContent)
	if got := decode[apigen.File](t, k.c.json(http.MethodGet, file, nil)); got.FolderId == nil || *got.FolderId != k.inside.Id {
		t.Errorf("restored into %v, want the folder it was in", got.FolderId)
	}

	// A finished upload answers for its file where that file is now.
	finished := uuid.New()
	_, err := s.pool.Exec(s.ctx, `INSERT INTO upload_sessions (id, user_id, connection_id, folder_id, name, content_type, size, file_id)
		VALUES ($1, $2, $3, $4, 'out.txt', 'text/plain', 5, $5)`, finished, k.c.a.id, k.c.a.connection, k.inside.Id, k.outsideFile.Id)
	if err != nil {
		t.Fatalf("insert upload: %v", err)
	}
	if rec := k.limited(http.MethodGet, "/api/v1/uploads/"+finished.String(), nil); rec.Code != http.StatusNotFound {
		t.Errorf("a finished upload whose file is outside: status = %d, want 404; body %s", rec.Code, rec.Body)
	}

	// Search is limited to the key's folder before the result limits apply.
	if _, err := s.pool.Exec(s.ctx, `INSERT INTO folders (user_id, name) SELECT $1, 'a-match-' || g FROM generate_series(1, 101) g`, k.c.a.id); err != nil {
		t.Fatalf("insert folders: %v", err)
	}
	match := k.c.folder("match inside", &k.root)
	results := decode[apigen.SearchResults](t, k.limited(http.MethodGet, "/api/v1/search?q=match", nil))
	if len(results.Folders) != 1 || results.Folders[0].Id != match.Id {
		t.Errorf("search found %d folders, want only the one inside", len(results.Folders))
	}
}

// A key's folder more than 1000 levels below a trashed one is still in the trash.
func testKeyFolderDeep(t *testing.T, s *server) {
	c := s.client(t)
	var deepest uuid.UUID
	_, err := s.pool.Exec(s.ctx, `DO $$
		DECLARE parent uuid;
		BEGIN
			INSERT INTO folders (user_id, name, trashed_at) VALUES ('`+c.a.id.String()+`', 'top', now()) RETURNING id INTO parent;
			FOR i IN 1..1001 LOOP
				INSERT INTO folders (user_id, parent_id, name) VALUES ('`+c.a.id.String()+`', parent, 'level ' || i) RETURNING id INTO parent;
			END LOOP;
		END $$`)
	if err != nil {
		t.Fatalf("make the chain: %v", err)
	}
	if err := s.pool.QueryRow(s.ctx, `SELECT id FROM folders WHERE user_id = $1 AND name = 'level 1001'`, c.a.id).Scan(&deepest); err != nil {
		t.Fatal(err)
	}
	scopes := httpx.ScopeFilesRead + "@" + deepest.String()
	if rec := c.keyRequest(http.MethodGet, "/api/v1/files", scopes, nil); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 under a trashed folder however deep", rec.Code)
	}
}
