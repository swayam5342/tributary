package gdrive

import (
	"crypto/md5" //nolint:gosec // Drive's own checksum.
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const folderMime = "application/vnd.google-apps.folder"

// fakeDrive is the slice of Google's token and Drive APIs the adapter uses.
type fakeDrive struct {
	t      *testing.T
	server *httptest.Server

	mu             sync.Mutex
	files          map[string]*fakeFile
	order          []string
	nextID         int
	uploads        map[string]*fakeFile
	wantCode       string
	gotVerifier    string
	omitRefresh    bool
	refreshRevoked bool
	refreshes      int
	// permissionFiles names each file whose permissions were touched.
	permissionFiles []string
	anyone          map[string]fakePermission
	shareForbidden  bool
	// limit and used are what the account reports. A limit of 0 means none.
	limit int64
	used  int64
	// discardBodies throws uploaded bytes away, so that the server does not count
	// towards the memory a test is measuring.
	discardBodies bool
	// thumbnails holds the image Google has made for a file, by file ID.
	thumbnails   map[string][]byte
	gotThumbPath string
	// What Google's resumable protocol needs, for uploads the adapter drives itself.
	sessions   map[string]*fakeSession
	lastBegin  fakeBegin
	real308    bool
	dropBytes  int64
	failChunks bool
}

// fakeBegin is what the adapter said when it started an upload.
type fakeBegin struct {
	length, contentType, parent, fields string
}

// fakeSession is a strict resumable upload, as the real service runs them.
type fakeSession struct {
	file     *fakeFile
	total    int64
	received int64
	finished *fakeFile
	fields   string
}

type fakeFile struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	MimeType     string   `json:"mimeType"`
	Parents      []string `json:"parents"`
	Size         string   `json:"size,omitempty"`
	ModifiedTime string   `json:"modifiedTime"`
	Trashed      bool     `json:"trashed"`
	Md5Checksum  string   `json:"md5Checksum,omitempty"`
	WebViewLink  string   `json:"webViewLink,omitempty"`
	// AppProperties are private to the app that set them.
	AppProperties map[string]string `json:"appProperties,omitempty"`
	body          []byte
	discarded     int64
}

func newFakeDrive(t *testing.T) *fakeDrive {
	t.Helper()
	f := &fakeDrive{
		t:          t,
		files:      map[string]*fakeFile{},
		uploads:    map[string]*fakeFile{},
		sessions:   map[string]*fakeSession{},
		wantCode:   "the-code",
		thumbnails: map[string][]byte{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", f.token)
	mux.HandleFunc("GET /drive/v3/about", f.authed(f.about))
	mux.HandleFunc("GET /drive/v3/files", f.authed(f.list))
	mux.HandleFunc("POST /drive/v3/files", f.authed(f.create))
	mux.HandleFunc("GET /drive/v3/files/{id}", f.authed(f.get))
	mux.HandleFunc("DELETE /drive/v3/files/{id}", f.authed(f.delete))
	mux.HandleFunc("PATCH /drive/v3/files/{id}", f.authed(f.update))
	mux.HandleFunc("GET /drive/v3/files/{id}/permissions", f.authed(f.listPermissions))
	mux.HandleFunc("POST /drive/v3/files/{id}/permissions", f.authed(f.createPermission))
	mux.HandleFunc("PATCH /drive/v3/files/{id}/permissions/{permission}", f.authed(f.updatePermission))
	mux.HandleFunc("DELETE /drive/v3/files/{id}/permissions/{permission}", f.authed(f.deletePermission))
	mux.HandleFunc("POST /upload/drive/v3/files", f.authed(f.upload))
	mux.HandleFunc("GET /thumb/{id}", f.authed(f.thumbnail))
	mux.HandleFunc("/upload/session/{id}", f.authed(f.chunk))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeDrive) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		if r.PostFormValue("code") != f.wantCode {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		f.gotVerifier = r.PostFormValue("code_verifier")
		body := map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 3600}
		if !f.omitRefresh {
			body["refresh_token"] = "the-refresh-token"
		}
		writeJSON(w, http.StatusOK, body)
	case "refresh_token":
		f.refreshes++
		if f.refreshRevoked || r.PostFormValue("refresh_token") != "the-refresh-token" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 3600})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (f *fakeDrive) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"code": 401, "message": "no token"}})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		next(w, r)
	}
}

func (f *fakeDrive) about(w http.ResponseWriter, _ *http.Request) {
	quota := map[string]string{"usage": strconv.FormatInt(f.used, 10)}
	if f.limit > 0 {
		quota["limit"] = strconv.FormatInt(f.limit, 10)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         map[string]string{"emailAddress": "person@example.org"},
		"storageQuota": quota,
	})
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "File not found"}})
}

// matches understands the only query shapes the adapter sends.
func matches(file *fakeFile, q string) bool {
	if file.Trashed {
		return false
	}
	if q == "trashed = false" {
		return true
	}
	isFolder := file.MimeType == folderMime
	if strings.Contains(q, "mimeType = '"+folderMime+"'") {
		return isFolder && strings.Contains(q, "name = '"+file.Name+"'")
	}
	if strings.Contains(q, "mimeType != '"+folderMime+"'") && isFolder {
		return false
	}
	parent, _, _ := strings.Cut(strings.TrimPrefix(q, "'"), "'")
	return slices.Contains(file.Parents, parent)
}

func (f *fakeDrive) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	var found []*fakeFile
	for _, id := range f.order {
		if file, ok := f.files[id]; ok && matches(file, q) {
			found = append(found, file)
		}
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	size, err := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if err != nil {
		size = 100
	}
	end := min(start+size, len(found))
	body := map[string]any{"files": found[min(start, len(found)):end]}
	if end < len(found) {
		body["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, body)
}

func (f *fakeDrive) store(file *fakeFile, body []byte) *fakeFile {
	f.nextID++
	file.ID = "file-" + strconv.Itoa(f.nextID)
	file.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	file.WebViewLink = "https://drive.google.com/file/d/" + file.ID + "/view"
	file.body = body
	if file.MimeType != folderMime {
		file.Size = strconv.FormatInt(int64(len(body))+file.discarded, 10)
		sum := md5.Sum(body) //nolint:gosec // Drive's own checksum.
		file.Md5Checksum = hex.EncodeToString(sum[:])
	}
	f.files[file.ID] = file
	f.order = append(f.order, file.ID)
	return file
}

func (f *fakeDrive) create(w http.ResponseWriter, r *http.Request) {
	var file fakeFile
	if err := json.NewDecoder(r.Body).Decode(&file); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, f.store(&file, nil))
}

func (f *fakeDrive) get(w http.ResponseWriter, r *http.Request) {
	file, ok := f.files[r.PathValue("id")]
	if !ok {
		notFound(w)
		return
	}
	if r.URL.Query().Get("fields") == "thumbnailLink" {
		body := map[string]string{}
		if f.thumbnails[file.ID] != nil {
			body["thumbnailLink"] = f.server.URL + "/thumb/" + file.ID + "=s220"
		}
		writeJSON(w, http.StatusOK, body)
		return
	}
	if r.URL.Query().Get("alt") == "media" {
		body := file.body
		var start, end int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err == nil {
			body = body[start : end+1]
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write(body)
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (f *fakeDrive) thumbnail(w http.ResponseWriter, r *http.Request) {
	f.gotThumbPath = r.URL.Path
	id, _, _ := strings.Cut(r.PathValue("id"), "=")
	body, ok := f.thumbnails[id]
	if !ok {
		notFound(w)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(body)
}

func (f *fakeDrive) delete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := f.files[id]; !ok {
		notFound(w)
		return
	}
	delete(f.files, id)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeDrive) update(w http.ResponseWriter, r *http.Request) {
	file, ok := f.files[r.PathValue("id")]
	if !ok {
		notFound(w)
		return
	}
	var change struct {
		Name    string `json:"name"`
		Trashed bool   `json:"trashed"`
		// A null entry removes that tag.
		AppProperties map[string]*string `json:"appProperties"`
	}
	if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if change.Name != "" {
		file.Name = change.Name
	}
	if change.Trashed {
		file.Trashed = true
	}
	for key, value := range change.AppProperties {
		if value == nil {
			delete(file.AppProperties, key)
			continue
		}
		if file.AppProperties == nil {
			file.AppProperties = map[string]string{}
		}
		file.AppProperties[key] = *value
	}
	query := r.URL.Query()
	if remove := query.Get("removeParents"); remove != "" {
		file.Parents = slices.DeleteFunc(file.Parents, func(p string) bool { return slices.Contains(strings.Split(remove, ","), p) })
	}
	if add := query.Get("addParents"); add != "" {
		file.Parents = append(file.Parents, add)
	}
	writeJSON(w, http.StatusOK, file)
}

// fakePermission is a public link on a file.
type fakePermission struct {
	ID                 string `json:"id"`
	Type               string `json:"type"`
	Role               string `json:"role"`
	AllowFileDiscovery *bool  `json:"allowFileDiscovery,omitempty"`
}

// permissionFile finds the file a request is about, and notes that it was touched.
func (f *fakeDrive) permissionFile(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	file, ok := f.files[id]
	if !ok {
		notFound(w)
		return "", false
	}
	f.permissionFiles = append(f.permissionFiles, file.Name)
	return id, true
}

func (f *fakeDrive) listPermissions(w http.ResponseWriter, r *http.Request) {
	id, ok := f.permissionFile(w, r)
	if !ok {
		return
	}
	found := []fakePermission{{ID: "owner", Type: "user", Role: "owner"}}
	if permission, ok := f.anyone[id]; ok {
		found = append(found, permission)
	}
	writeJSON(w, http.StatusOK, map[string]any{"permissions": found})
}

func (f *fakeDrive) createPermission(w http.ResponseWriter, r *http.Request) {
	id, ok := f.permissionFile(w, r)
	if !ok {
		return
	}
	if f.shareForbidden {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var permission fakePermission
	if err := json.NewDecoder(r.Body).Decode(&permission); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if _, exists := f.anyone[id]; exists {
		f.t.Error("a second public permission on one file")
	}
	permission.ID = "anyoneWithLink"
	if f.anyone == nil {
		f.anyone = map[string]fakePermission{}
	}
	f.anyone[id] = permission
	writeJSON(w, http.StatusOK, permission)
}

func (f *fakeDrive) updatePermission(w http.ResponseWriter, r *http.Request) {
	id, ok := f.permissionFile(w, r)
	if !ok {
		return
	}
	var change fakePermission
	if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	permission := f.anyone[id]
	permission.Role = change.Role
	f.anyone[id] = permission
	writeJSON(w, http.StatusOK, permission)
}

func (f *fakeDrive) deletePermission(w http.ResponseWriter, r *http.Request) {
	id, ok := f.permissionFile(w, r)
	if !ok {
		return
	}
	delete(f.anyone, id)
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeDrive) upload(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Query().Get("uploadType") {
	case "multipart":
		f.uploadMultipart(w, r)
	case "resumable":
		var file fakeFile
		if err := json.NewDecoder(r.Body).Decode(&file); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		file.MimeType = r.Header.Get("X-Upload-Content-Type")
		if length := r.Header.Get("X-Upload-Content-Length"); length != "" {
			f.beginSession(w, r, &file, length)
			return
		}
		session := fmt.Sprintf("s%d", len(f.uploads)+1)
		f.uploads[session] = &file
		w.Header().Set("Location", f.server.URL+"/upload/session/"+session)
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "unknown upload type", http.StatusBadRequest)
	}
}

func (f *fakeDrive) uploadMultipart(w http.ResponseWriter, r *http.Request) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	metadata, err := reader.NextPart()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var file fakeFile
	if err := json.NewDecoder(metadata).Decode(&file); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	media, err := reader.NextPart()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	file.MimeType = media.Header.Get("Content-Type")
	body, err := io.ReadAll(media)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, f.store(&file, body))
}

// chunk takes one piece of a resumable upload. The last chunk states the total.
func (f *fakeDrive) chunk(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	if s, ok := f.sessions[session]; ok {
		f.sessionChunk(w, r, session, s)
		return
	}
	if strings.HasPrefix(session, "r") {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		notFound(w)
		return
	}
	file, ok := f.uploads[session]
	if !ok {
		notFound(w)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if f.discardBodies {
		file.discarded += int64(len(body))
	} else {
		file.body = append(file.body, body...)
	}
	total := r.Header.Get("Content-Range")[strings.LastIndexByte(r.Header.Get("Content-Range"), '/')+1:]
	if total == "*" {
		// Google answers this way when the client sends X-GUploader-No-308.
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", int64(len(file.body))+file.discarded-1))
		w.Header().Set("X-Http-Status-Code-Override", "308")
		w.WriteHeader(http.StatusOK)
		return
	}
	delete(f.uploads, session)
	writeJSON(w, http.StatusOK, f.store(file, file.body))
}

func (f *fakeDrive) beginSession(w http.ResponseWriter, r *http.Request, file *fakeFile, length string) {
	total, err := strconv.ParseInt(length, 10, 64)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var parent string
	if len(file.Parents) > 0 {
		parent = file.Parents[0]
	}
	fields := r.URL.Query().Get("fields")
	f.lastBegin = fakeBegin{length: length, contentType: r.Header.Get("X-Upload-Content-Type"), parent: parent, fields: fields}
	session := fmt.Sprintf("r%d", len(f.sessions)+1)
	f.sessions[session] = &fakeSession{file: file, total: total, fields: fields}
	w.Header().Set("Location", f.server.URL+"/upload/session/"+session)
	w.WriteHeader(http.StatusOK)
}

func (f *fakeDrive) expireSessions() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = map[string]*fakeSession{}
}

// answerProgress sends Google's answer to an unfinished upload: a 308, or a 200
// that says so when the client asked for one and real308 isn't set.
func (f *fakeDrive) answerProgress(w http.ResponseWriter, r *http.Request, s *fakeSession) {
	if s.received > 0 {
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", s.received-1))
	}
	if !f.real308 && r.Header.Get("X-GUploader-No-308") == "yes" {
		w.Header().Set("X-Http-Status-Code-Override", "308")
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusPermanentRedirect)
}

// sessionChunk is as fussy as Google: the range has to be exact, and every chunk
// but the last has to be a multiple of 256 KiB.
func (f *fakeDrive) sessionChunk(w http.ResponseWriter, r *http.Request, id string, s *fakeSession) {
	if r.Method == http.MethodDelete {
		delete(f.sessions, id)
		w.WriteHeader(499)
		return
	}
	header := r.Header.Get("Content-Range")
	if header == fmt.Sprintf("bytes */%d", s.total) {
		if s.finished != nil {
			writeJSON(w, http.StatusOK, s.finished)
			return
		}
		f.answerProgress(w, r, s)
		return
	}
	var start, end, total int64
	if _, err := fmt.Sscanf(header, "bytes %d-%d/%d", &start, &end, &total); err != nil || total != s.total || start != s.received {
		http.Error(w, "bad Content-Range: "+header, http.StatusBadRequest)
		return
	}
	length := end - start + 1
	if r.ContentLength != length {
		http.Error(w, "Content-Length doesn't match the range", http.StatusBadRequest)
		return
	}
	last := end+1 == total
	if !last && length%(256<<10) != 0 {
		http.Error(w, "a chunk must be a multiple of 256 KiB", http.StatusBadRequest)
		return
	}
	var body []byte
	var err error
	if f.discardBodies {
		var read int64
		read, err = io.Copy(io.Discard, r.Body)
		s.file.discarded += read
	} else {
		body, err = io.ReadAll(r.Body)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if f.failChunks {
		http.Error(w, "backend error", http.StatusServiceUnavailable)
		return
	}
	s.file.body = append(s.file.body, body...)
	s.received += length
	if last {
		s.finished = f.store(s.file, s.file.body)
		writeJSON(w, http.StatusOK, s.finished)
		return
	}
	if f.dropBytes > 0 {
		s.received -= f.dropBytes
		s.file.body = s.file.body[:s.received]
	}
	f.answerProgress(w, r, s)
}

func (f *fakeDrive) countFolders() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, file := range f.files {
		if file.MimeType == folderMime {
			count++
		}
	}
	return count
}
