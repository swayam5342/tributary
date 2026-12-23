package files

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/oapi-codegen/runtime/types"

	"github.com/swayam5342/tributary/internal/httpx"
	"github.com/swayam5342/tributary/internal/httpx/apigen"
	"github.com/swayam5342/tributary/internal/provider"
	"github.com/swayam5342/tributary/internal/storage"
)

// Error codes the files API adds to the shared ones. Clients may depend on these.
const (
	codeInvalidUpload       = "invalid_upload"
	codeInvalidName         = "invalid_name"
	codeInvalidMove         = "invalid_move"
	codeParentTrashed       = "parent_trashed"
	codeNotInTrash          = "not_in_trash"
	codeFileTooLarge        = "file_too_large"
	codeConnectionNotFound  = "connection_not_found"
	codeProviderUnavailable = "provider_unavailable"
	codeFileUnavailable     = "file_unavailable"
	codeInvalidSearch       = "invalid_search"
	codeNoStorage           = "no_storage"
	codeStorageFull         = "storage_full"
	codeNoThumbnail         = "no_thumbnail"
	codeInvalidChunk        = "invalid_chunk"
	codeInvalidImport       = "invalid_import"
	codeLinksDisabled       = "links_disabled"
	codeInvalidShare        = "invalid_share"
	codeShareNotFound       = "share_not_found"
	codeShareRefused        = "share_refused"
	codeFileMoving          = "file_moving"
	codeFileShared          = "file_shared"
	codeInvalidTransfer     = "invalid_transfer"
	codeTransferNotFound    = "transfer_not_found"
	codeExternalFile        = "external_file"
	codeNoOtherAccount      = "no_other_account"
	codeAccountEmptying     = "account_emptying"
	codeInvalidZip          = "invalid_zip"
	codeZipTooLarge         = "zip_too_large"
	codeOffsetMismatch      = "offset_mismatch"
	codeUploadExpired       = "upload_expired"
	codeFileEncrypted       = "file_encrypted"
	codeSplitFile           = "split_file"
)

// contentPolicy goes on every response that carries a user's file, so that even
// a file a browser decides to render can't run anything on this origin.
const contentPolicy = "sandbox"

// inlineTypes are the only types shown in the browser, and how. It's a list of
// exact types rather than image/* because an SVG is an image that can run scripts.
var inlineTypes = map[string]apigen.FilePreview{
	"image/png":       apigen.Image,
	"image/jpeg":      apigen.Image,
	"image/gif":       apigen.Image,
	"image/webp":      apigen.Image,
	"image/avif":      apigen.Image,
	"image/bmp":       apigen.Image,
	"video/mp4":       apigen.Video,
	"video/webm":      apigen.Video,
	"video/ogg":       apigen.Video,
	"application/pdf": apigen.Pdf,
}

// textTypes are shown as plain text by the app, along with anything under text/. The bytes
// are still served as a download: the app reads them and puts them on the page as text, so
// nothing in the file can run.
var textTypes = map[string]bool{
	"application/json":       true,
	"application/xml":        true,
	"application/yaml":       true,
	"application/x-yaml":     true,
	"application/toml":       true,
	"application/sql":        true,
	"application/javascript": true,
	"application/typescript": true,
	"application/x-sh":       true,
	"image/svg+xml":          true,
}

// textExtensions catch the code and config files that browsers upload with no useful type.
var textExtensions = map[string]bool{
	".bash": true, ".bat": true, ".c": true, ".cfg": true, ".cjs": true, ".conf": true, ".cpp": true,
	".cs": true, ".css": true, ".csv": true, ".dart": true, ".go": true, ".h": true, ".hpp": true,
	".html": true, ".ini": true, ".java": true, ".js": true, ".json": true, ".jsx": true, ".kt": true,
	".log": true, ".lua": true, ".md": true, ".mjs": true, ".php": true, ".ps1": true, ".py": true,
	".r": true, ".rb": true, ".rs": true, ".scss": true, ".sh": true, ".sql": true, ".svelte": true,
	".swift": true, ".toml": true, ".ts": true, ".tsv": true, ".tsx": true, ".txt": true, ".vue": true,
	".xml": true, ".yaml": true, ".yml": true,
}

func previewOf(contentType, name string) apigen.FilePreview {
	if preview, ok := inlineTypes[contentType]; ok {
		return preview
	}
	if strings.HasPrefix(contentType, "text/") || textTypes[contentType] || textExtensions[strings.ToLower(path.Ext(name))] {
		return apigen.Text
	}
	return apigen.None
}

// Handler serves the file routes.
type Handler struct {
	service *Service
	logger  *slog.Logger
}

// NewHandler returns a Handler for service.
func NewHandler(service *Service, logger *slog.Logger) *Handler {
	return &Handler{service: service, logger: logger}
}

func userID(r *http.Request) types.UUID {
	principal, _ := httpx.PrincipalFrom(r.Context())
	return principal.UserID
}

// keyFolder is the folder the request's API key is limited to, or nil for a session or
// a key that isn't limited. See keyfolder.go.
func keyFolder(r *http.Request) *types.UUID {
	principal, _ := httpx.PrincipalFrom(r.Context())
	if principal.Key == nil {
		return nil
	}
	return principal.Key.FolderID
}

// reachesFile answers for the handler when a limited key asks for a file outside its folder.
func (h *Handler) reachesFile(w http.ResponseWriter, r *http.Request, id types.UUID) bool {
	if err := h.service.KeyReachesFile(r.Context(), userID(r), keyFolder(r), id); err != nil {
		h.fail(w, r, err)
		return false
	}
	return true
}

// reachesFolder answers for the handler when a limited key asks for a folder outside its own.
func (h *Handler) reachesFolder(w http.ResponseWriter, r *http.Request, id types.UUID) bool {
	if err := h.service.KeyReachesFolder(r.Context(), userID(r), keyFolder(r), id); err != nil {
		h.fail(w, r, err)
		return false
	}
	return true
}

// place turns a folder a request named into one its key may use. False means it answered.
func (h *Handler) place(w http.ResponseWriter, r *http.Request, folder **types.UUID) bool {
	placed, err := h.service.KeyPlace(r.Context(), userID(r), keyFolder(r), *folder)
	if err != nil {
		h.fail(w, r, err)
		return false
	}
	*folder = placed
	return true
}

// ListFolder implements apigen.ServerInterface.
func (h *Handler) ListFolder(w http.ResponseWriter, r *http.Request, params apigen.ListFolderParams) {
	if !h.place(w, r, &params.FolderId) {
		return
	}
	contents, err := h.service.List(r.Context(), userID(r), params.FolderId)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	path, ok := KeyPath(contents.Path, keyFolder(r))
	if !ok {
		h.fail(w, r, ErrFolderNotFound)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.FolderContents{
		Path:        toAPIFolders(path),
		Folders:     toAPIFolders(contents.Folders),
		Files:       toAPIFiles(contents.Files),
		Encrypted:   contents.Encrypted,
		KeepsCopies: contents.KeepsCopies,
	})
}

// UploadFile implements apigen.ServerInterface. The body goes straight to the
// provider as a stream.
func (h *Handler) UploadFile(w http.ResponseWriter, r *http.Request, params apigen.UploadFileParams) {
	if params.Name == nil {
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidUpload, "An upload needs a file name.")
		return
	}
	skip := params.OnDuplicate != nil && *params.OnDuplicate == apigen.Skip
	if params.OnDuplicate != nil && !skip && *params.OnDuplicate != apigen.Keep {
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidUpload, "on_duplicate is keep or skip.")
		return
	}
	if principal, _ := httpx.PrincipalFrom(r.Context()); skip && principal.Key != nil && !slices.Contains(principal.Key.Scopes, httpx.ScopeFilesRead) {
		// A skip answers with a file that's already there, which is reading.
		httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden, "on_duplicate=skip needs the files:read scope.")
		return
	}
	md5 := ""
	if params.Md5 != nil {
		var ok bool
		if md5, ok = cleanMD5(*params.Md5); !ok || !skip {
			httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidUpload, "md5 is 32 hex characters, and only goes with on_duplicate=skip.")
			return
		}
	}
	if !h.place(w, r, &params.FolderId) {
		return
	}
	file, created, err := h.service.Upload(r.Context(), userID(r), UploadInput{
		ConnectionID:  params.ConnectionId,
		FolderID:      params.FolderId,
		Name:          *params.Name,
		ContentType:   r.Header.Get("Content-Type"),
		Size:          r.ContentLength,
		Body:          r.Body,
		SkipDuplicate: skip,
		MD5:           md5,
		Within:        keyFolder(r),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	httpx.WriteJSON(w, status, toAPIFile(file))
}

// MatchFiles implements apigen.ServerInterface.
func (h *Handler) MatchFiles(w http.ResponseWriter, r *http.Request, params apigen.MatchFilesParams) {
	var md5 string
	var size int64
	ok := params.Md5 != nil && params.Size != nil
	if ok {
		md5, ok = cleanMD5(*params.Md5)
	}
	if ok {
		var err error
		size, err = strconv.ParseInt(*params.Size, 10, 64)
		ok = err == nil && size >= 0
	}
	if !ok {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, "md5 is 32 hex characters, and size is a number of bytes.")
		return
	}
	files, err := h.service.Matches(r.Context(), userID(r), md5, size, keyFolder(r))
	if err == nil {
		// Also refuses a key whose folder is in the trash.
		var kept Listing
		kept, err = h.service.KeyListing(r.Context(), userID(r), keyFolder(r), Listing{Files: files})
		files = kept.Files
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.FileList{Files: toAPIFiles(files)})
}

// cleanMD5 lowercases an MD5 given in hex, which is how accounts write them.
func cleanMD5(raw string) (string, bool) {
	sum := strings.ToLower(raw)
	if len(sum) != 32 || strings.Trim(sum, "0123456789abcdef") != "" {
		return "", false
	}
	return sum, true
}

// GetFile implements apigen.ServerInterface.
func (h *Handler) GetFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	if !h.reachesFile(w, r, id) {
		return
	}
	file, err := h.service.Get(r.Context(), userID(r), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFile(file))
}

// DownloadFile implements apigen.ServerInterface.
func (h *Handler) DownloadFile(w http.ResponseWriter, r *http.Request, id types.UUID, params apigen.DownloadFileParams) {
	if !h.reachesFile(w, r, id) {
		return
	}
	file, err := h.service.Get(r.Context(), userID(r), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	rng, satisfiable := parseRange(r.Header.Get("Range"), file.Size)
	if !satisfiable {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(file.Size, 10))
		httpx.WriteError(w, r, http.StatusRequestedRangeNotSatisfiable, httpx.CodeBadRequest, "The requested range isn't in this file.")
		return
	}
	reader, err := h.service.Open(r.Context(), userID(r), id, rng)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer func() { _ = reader.Close() }()

	_, allowed := inlineTypes[file.ContentType]
	inline := params.Disposition != nil && *params.Disposition == apigen.Inline && allowed
	header := w.Header()
	header.Set("Content-Security-Policy", contentPolicy)
	header.Set("Content-Disposition", contentDisposition(inline, file.Name))
	header.Set("Accept-Ranges", "bytes")
	if inline {
		header.Set("Content-Type", file.ContentType)
	} else {
		header.Set("Content-Type", defaultType)
	}

	length, status := file.Size, http.StatusOK
	if rng != nil {
		length, status = rng.End-rng.Start+1, http.StatusPartialContent
		header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rng.Start, rng.End, file.Size))
	}
	header.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(status)
	h.stream(w, r, reader)
}

// stream copies a body to the client. Headers are already sent by now, so the
// only way left to report a failure is to cut the connection, which tells the
// client the file is incomplete instead of letting it keep a truncated copy.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request, body io.Reader) {
	if _, err := io.Copy(w, body); err != nil {
		h.logger.WarnContext(r.Context(), "stream file",
			"request_id", httpx.RequestID(r.Context()), "error", err)
		panic(http.ErrAbortHandler)
	}
}

// thumbnailTypes are the only image types passed on as thumbnails. Google sends
// these, but the rule for what displays inline doesn't depend on trusting it.
var thumbnailTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
	"image/gif":  true,
}

// GetThumbnail implements apigen.ServerInterface.
func (h *Handler) GetThumbnail(w http.ResponseWriter, r *http.Request, id types.UUID) {
	if !h.reachesFile(w, r, id) {
		return
	}
	thumbnail, err := h.service.Thumbnail(r.Context(), userID(r), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer func() { _ = thumbnail.Body.Close() }()

	contentType, _, err := mime.ParseMediaType(thumbnail.ContentType)
	if err != nil || !thumbnailTypes[contentType] {
		h.fail(w, r, provider.ErrNoThumbnail)
		return
	}
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Security-Policy", contentPolicy)
	header.Set("Cache-Control", "private, max-age=3600")
	h.stream(w, r, thumbnail.Body)
}

// contentDisposition builds the header. The mime package quotes and encodes the
// name, which is what stops one from breaking out of the header.
func contentDisposition(inline bool, name string) string {
	kind := "attachment"
	if inline {
		kind = "inline"
	}
	if header := mime.FormatMediaType(kind, map[string]string{"filename": name}); header != "" {
		return header
	}
	return kind
}

// parseRange reads a Range header. It returns a nil range for the whole file,
// and false if the range can't be met. Anything it doesn't understand, including
// multiple ranges, is ignored, which the HTTP spec allows.
func parseRange(header string, size int64) (*provider.ByteRange, bool) {
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok || strings.Contains(spec, ",") || size == 0 {
		return nil, true
	}
	first, last, ok := strings.Cut(spec, "-")
	if !ok {
		return nil, true
	}
	if first == "" {
		suffix, err := strconv.ParseInt(last, 10, 64)
		if err != nil || suffix < 0 {
			return nil, true
		}
		if suffix == 0 {
			return nil, false
		}
		return &provider.ByteRange{Start: max(size-suffix, 0), End: size - 1}, true
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return nil, true
	}
	end := size - 1
	if last != "" {
		if end, err = strconv.ParseInt(last, 10, 64); err != nil || end < start {
			return nil, true
		}
	}
	if start >= size {
		return nil, false
	}
	return &provider.ByteRange{Start: start, End: min(end, size-1)}, true
}

// RenameFile implements apigen.ServerInterface.
func (h *Handler) RenameFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.NameInput
	if !httpx.DecodeJSON(w, r, &body) || !h.reachesFile(w, r, id) {
		return
	}
	file, err := h.service.RenameFile(r.Context(), userID(r), id, body.Name)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFile(file))
}

// MoveFile implements apigen.ServerInterface.
func (h *Handler) MoveFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.MoveFileInput
	if !httpx.DecodeJSON(w, r, &body) || !h.reachesFile(w, r, id) || !h.place(w, r, &body.FolderId) {
		return
	}
	file, err := h.service.MoveFile(r.Context(), userID(r), id, body.FolderId)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFile(file))
}

// TrashFile implements apigen.ServerInterface.
func (h *Handler) TrashFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	if !h.reachesFile(w, r, id) {
		return
	}
	h.noContent(w, r, h.service.TrashFile(r.Context(), userID(r), id, httpx.ClientIP(r.Context())))
}

// ListRecentFiles implements apigen.ServerInterface.
func (h *Handler) ListRecentFiles(w http.ResponseWriter, r *http.Request) {
	files, err := h.service.Recent(r.Context(), userID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.FileList{Files: toAPIFiles(files)})
}

// ListStarredFiles implements apigen.ServerInterface.
func (h *Handler) ListStarredFiles(w http.ResponseWriter, r *http.Request) {
	files, err := h.service.Starred(r.Context(), userID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.FileList{Files: toAPIFiles(files)})
}

// StarFile implements apigen.ServerInterface.
func (h *Handler) StarFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	h.noContent(w, r, h.service.SetStarred(r.Context(), userID(r), id, true))
}

// UnstarFile implements apigen.ServerInterface.
func (h *Handler) UnstarFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	h.noContent(w, r, h.service.SetStarred(r.Context(), userID(r), id, false))
}

// RestoreFile implements apigen.ServerInterface.
func (h *Handler) RestoreFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	if err := h.service.KeyRestoresFile(r.Context(), userID(r), keyFolder(r), id); err != nil {
		h.fail(w, r, err)
		return
	}
	h.noContent(w, r, h.service.RestoreFile(r.Context(), userID(r), id))
}

// DeleteFile implements apigen.ServerInterface.
func (h *Handler) DeleteFile(w http.ResponseWriter, r *http.Request, id types.UUID) {
	h.noContent(w, r, h.service.DeleteFile(r.Context(), userID(r), id, httpx.ClientIP(r.Context())))
}

// SetFolderEncryption implements apigen.ServerInterface.
func (h *Handler) SetFolderEncryption(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.FolderEncryption
	if !httpx.DecodeJSON(w, r, &body) || !h.reachesFolder(w, r, id) {
		return
	}
	folder, err := h.service.SetFolderEncryption(r.Context(), userID(r), id, body.Encrypted, httpx.ClientIP(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFolder(folder))
}

// SetFolderKeepCopy implements apigen.ServerInterface.
func (h *Handler) SetFolderKeepCopy(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.KeepCopy
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	folder, err := h.service.SetFolderKeepCopy(r.Context(), userID(r), id, body.KeepCopy)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFolder(folder))
}

// SetFileKeepCopy implements apigen.ServerInterface.
func (h *Handler) SetFileKeepCopy(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.KeepCopy
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	file, err := h.service.SetFileKeepCopy(r.Context(), userID(r), id, body.KeepCopy)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFile(file))
}

// CreateFolder implements apigen.ServerInterface.
func (h *Handler) CreateFolder(w http.ResponseWriter, r *http.Request) {
	var body apigen.FolderInput
	if !httpx.DecodeJSON(w, r, &body) || !h.place(w, r, &body.ParentId) {
		return
	}
	folder, err := h.service.CreateFolder(r.Context(), userID(r), body.ParentId, body.Name)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toAPIFolder(folder))
}

// RenameFolder implements apigen.ServerInterface.
func (h *Handler) RenameFolder(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.NameInput
	if !httpx.DecodeJSON(w, r, &body) || !h.reachesFolder(w, r, id) {
		return
	}
	folder, err := h.service.RenameFolder(r.Context(), userID(r), id, body.Name)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFolder(folder))
}

// MoveFolder implements apigen.ServerInterface.
func (h *Handler) MoveFolder(w http.ResponseWriter, r *http.Request, id types.UUID) {
	var body apigen.MoveFolderInput
	if !httpx.DecodeJSON(w, r, &body) || !h.reachesFolder(w, r, id) || !h.place(w, r, &body.ParentId) {
		return
	}
	folder, err := h.service.MoveFolder(r.Context(), userID(r), id, body.ParentId)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toAPIFolder(folder))
}

// TrashFolder implements apigen.ServerInterface.
func (h *Handler) TrashFolder(w http.ResponseWriter, r *http.Request, id types.UUID) {
	if !h.reachesFolder(w, r, id) {
		return
	}
	h.noContent(w, r, h.service.TrashFolder(r.Context(), userID(r), id, httpx.ClientIP(r.Context())))
}

// RestoreFolder implements apigen.ServerInterface.
func (h *Handler) RestoreFolder(w http.ResponseWriter, r *http.Request, id types.UUID) {
	if err := h.service.KeyRestoresFolder(r.Context(), userID(r), keyFolder(r), id); err != nil {
		h.fail(w, r, err)
		return
	}
	h.noContent(w, r, h.service.RestoreFolder(r.Context(), userID(r), id))
}

// DeleteFolder implements apigen.ServerInterface.
func (h *Handler) DeleteFolder(w http.ResponseWriter, r *http.Request, id types.UUID) {
	h.noContent(w, r, h.service.DeleteFolder(r.Context(), userID(r), id, httpx.ClientIP(r.Context())))
}

// ListTrash implements apigen.ServerInterface.
func (h *Handler) ListTrash(w http.ResponseWriter, r *http.Request) {
	trash, err := h.service.ListTrash(r.Context(), userID(r))
	if err == nil {
		trash, err = h.service.KeyListing(r.Context(), userID(r), keyFolder(r), trash)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.Trash{Folders: toAPIFolders(trash.Folders), Files: toAPIFiles(trash.Files)})
}

// Search implements apigen.ServerInterface.
func (h *Handler) Search(w http.ResponseWriter, r *http.Request, params apigen.SearchParams) {
	query := ""
	if params.Q != nil {
		query = *params.Q
	}
	sort := ""
	if params.Sort != nil {
		sort = *params.Sort
	}
	results, err := h.service.Search(r.Context(), userID(r), query, sort, keyFolder(r))
	if err == nil {
		results, err = h.service.KeyListing(r.Context(), userID(r), keyFolder(r), results)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.SearchResults{Folders: toAPIFolders(results.Folders), Files: toAPIFiles(results.Files)})
}

// EmptyTrash implements apigen.ServerInterface.
func (h *Handler) EmptyTrash(w http.ResponseWriter, r *http.Request) {
	h.noContent(w, r, h.service.EmptyTrash(r.Context(), userID(r), httpx.ClientIP(r.Context())))
}

func (h *Handler) noContent(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fail sends the response for a service error. Why a provider failed goes to the
// logs only, because the reason can name internal addresses.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrFileNotFound), errors.Is(err, ErrFolderNotFound), errors.Is(err, ErrUploadNotFound), errors.Is(err, ErrProblemNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "Not found.")
	case errors.Is(err, storage.ErrConnectionNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, codeConnectionNotFound, "That storage connection doesn't exist.")
	case errors.Is(err, ErrInvalidName):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidName,
			"Use a name up to 255 characters long, without slashes.")
	case errors.Is(err, ErrInvalidMove):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidMove, "A folder can't move into itself.")
	case errors.Is(err, ErrNotInTrash):
		httpx.WriteError(w, r, http.StatusConflict, codeNotInTrash, "Move this to the trash before deleting it.")
	case errors.Is(err, ErrParentTrashed):
		httpx.WriteError(w, r, http.StatusConflict, codeParentTrashed, "Restore the folder this was in first.")
	case errors.Is(err, ErrFileTooLarge):
		httpx.WriteError(w, r, http.StatusRequestEntityTooLarge, codeFileTooLarge, "This file is larger than this server allows.")
	case errors.Is(err, ErrObjectMissing):
		httpx.WriteError(w, r, http.StatusNotFound, codeFileUnavailable, "This file is no longer in its storage account.")
	case errors.Is(err, provider.ErrNoThumbnail):
		httpx.WriteError(w, r, http.StatusNotFound, codeNoThumbnail, "This file has no thumbnail.")
	case errors.Is(err, ErrInvalidSearch):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidSearch, "Enter something to search for.")
	case errors.Is(err, ErrInvalidUpload):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidUpload, "An upload needs a name and a size.")
	case errors.Is(err, ErrInvalidImport):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidImport, "Pick between 1 and 100 files.")
	case errors.Is(err, ErrLinksDisabled):
		httpx.WriteError(w, r, http.StatusForbidden, codeLinksDisabled, "The admin hasn't turned on Google links for this server.")
	case errors.Is(err, ErrInvalidShare):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidShare, "Choose a role, and an expiry that's in the future.")
	case errors.Is(err, ErrShareNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, codeShareNotFound, "This file doesn't have a Google link.")
	case errors.Is(err, provider.ErrShareRefused):
		httpx.WriteError(w, r, http.StatusConflict, codeShareRefused, "Google refused the link. Work and school accounts can forbid public links.")
	case errors.Is(err, ErrFileMoving):
		httpx.WriteError(w, r, http.StatusConflict, codeFileMoving, "This file is moving to another account. Make the link once it's there.")
	case errors.Is(err, ErrFileShared):
		httpx.WriteError(w, r, http.StatusConflict, codeFileShared, "A move gives a file a new address, which would break its Google link. Remove the link first.")
	case errors.Is(err, ErrInvalidTransfer):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidTransfer, "Choose between 1 and 200 files to move.")
	case errors.Is(err, ErrTransferNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, codeTransferNotFound, "That move isn't in the queue any more.")
	case errors.Is(err, ErrSplitFile):
		httpx.WriteError(w, r, http.StatusConflict, codeSplitFile, "This file is split across accounts, so it can't do that.")
	case errors.Is(err, ErrFileEncrypted):
		httpx.WriteError(w, r, http.StatusConflict, codeFileEncrypted, "Google only has this file encrypted, so a link to it couldn't be opened.")
	case errors.Is(err, ErrExternalFile):
		httpx.WriteError(w, r, http.StatusConflict, codeExternalFile, "Files added from Drive stay in their own account.")
	case errors.Is(err, storage.ErrNoOtherAccount):
		httpx.WriteError(w, r, http.StatusConflict, codeNoOtherAccount, "There's no other working account to move these files to.")
	case errors.Is(err, storage.ErrAccountDraining):
		httpx.WriteError(w, r, http.StatusConflict, codeAccountEmptying, "That account is being emptied, so nothing new can go in it.")
	case errors.Is(err, ErrInvalidZip):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidZip, "Choose between 1 and 200 items to download.")
	case errors.Is(err, ErrZipTooLarge):
		httpx.WriteError(w, r, http.StatusBadRequest, codeZipTooLarge, "That's too many files for one zip. Choose fewer than 2,000.")
	case errors.Is(err, ErrInvalidChunk):
		httpx.WriteError(w, r, http.StatusBadRequest, codeInvalidChunk, "This piece of the file isn't valid.")
	case errors.Is(err, ErrOffsetMismatch):
		httpx.WriteError(w, r, http.StatusConflict, codeOffsetMismatch, "This piece doesn't start where the upload is.")
	case errors.Is(err, ErrUploadExpired):
		httpx.WriteError(w, r, http.StatusGone, codeUploadExpired, "This upload expired. Start it again.")
	case errors.Is(err, storage.ErrNoStorage):
		httpx.WriteError(w, r, http.StatusConflict, codeNoStorage, "Link a Google Drive account before uploading.")
	case errors.Is(err, storage.ErrStorageFull):
		httpx.WriteError(w, r, http.StatusInsufficientStorage, codeStorageFull, "No linked account has room for this file.")
	case errors.Is(err, ErrProviderFailed), errors.Is(err, storage.ErrStorageUnavailable):
		h.logger.WarnContext(r.Context(), "storage provider failed",
			"request_id", httpx.RequestID(r.Context()), "error", err)
		httpx.WriteError(w, r, http.StatusBadGateway, codeProviderUnavailable, "The storage account couldn't be reached.")
	default:
		h.logger.ErrorContext(r.Context(), "file request failed",
			"request_id", httpx.RequestID(r.Context()), "error", err)
		httpx.WriteError(w, r, http.StatusInternalServerError, httpx.CodeInternal, "Something went wrong.")
	}
}

func toAPIFile(f File) apigen.File {
	return apigen.File{
		Id:               f.ID,
		Name:             f.Name,
		Size:             f.Size,
		ContentType:      f.ContentType,
		External:         f.External,
		Starred:          f.Starred,
		Preview:          previewOf(f.ContentType, f.Name),
		Encrypted:        f.Encrypted,
		Parts:            f.Parts,
		CopiedParts:      f.CopiedParts,
		KeepCopy:         f.KeepCopy,
		CopyConnectionId: f.CopyConnectionID,
		ConnectionId:     f.ConnectionID,
		FolderId:         f.FolderID,
		TrashedAt:        f.TrashedAt,
		CreatedAt:        f.CreatedAt,
		UpdatedAt:        f.UpdatedAt,
	}
}

func toAPIFiles(files []File) []apigen.File {
	body := make([]apigen.File, 0, len(files))
	for _, f := range files {
		body = append(body, toAPIFile(f))
	}
	return body
}

func toAPIFolder(f Folder) apigen.Folder {
	return apigen.Folder{
		Id:        f.ID,
		Name:      f.Name,
		ParentId:  f.ParentID,
		Encrypted: f.Encrypted,
		KeepCopy:  f.KeepCopy,
		TrashedAt: f.TrashedAt,
		CreatedAt: f.CreatedAt,
		UpdatedAt: f.UpdatedAt,
	}
}

func toAPIFolders(folders []Folder) []apigen.Folder {
	body := make([]apigen.Folder, 0, len(folders))
	for _, f := range folders {
		body = append(body, toAPIFolder(f))
	}
	return body
}

// GetUsage implements apigen.ServerInterface.
func (h *Handler) GetUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := h.service.Usage(r.Context(), userID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, apigen.Usage{PhotoBytes: usage.Photo, VideoBytes: usage.Video, DocumentBytes: usage.Document})
}
