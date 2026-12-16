package studio

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/extract"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/skills"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The files endpoints work on the user's own workspace. Every path is inside
// the user's home folder, which is "/": a path cannot name anything else, and
// another user's files cannot be named at all.

// fileCall holds what a files endpoint needs after the checks.
type fileCall struct {
	f *files.Service
	p string // the user's owner ID
	a workspace.Actor
}

// files checks that the workspace is on and the user has a home. On failure it
// has written the response and returns false.
func (h *Handlers) files(c echo.Context) (fileCall, bool) {
	fc, ok := h.fileScope(c)
	if !ok {
		return fileCall{}, false
	}
	if err := fc.f.EnsureHome(c.Request().Context(), fc.p); err != nil {
		_ = failFile(c, err)
		return fileCall{}, false
	}
	return fc, true
}

// fileScope resolves the authenticated actor without creating a home. Trash
// reads must not acquire a workspace writer lock, even on a cold frontend.
func (h *Handlers) fileScope(c echo.Context) (fileCall, bool) {
	f := h.svc.Files()
	if !f.Available() {
		_ = fail(c, http.StatusConflict, "files_off", f.Unavailable())
		return fileCall{}, false
	}
	p := h.svc.Principal(userID(c))
	return fileCall{f: f, p: p, a: f.Actor(p)}, true
}

// fileRules maps the errors of the workspace. A path the user cannot reach is
// the same answer as one that does not exist.
var fileRules = []errRule{
	fixed(http.StatusServiceUnavailable, "trash_index_not_ready", "the Trash index is not ready", workspace.ErrTrashIndexNotReady),
	fixed(http.StatusNotFound, typeNotFound, "not found", workspace.ErrNotFound, workspace.ErrReadOnly, workspace.ErrNotAdmin),
	fixed(http.StatusServiceUnavailable, typeServerError, "the add-ons cannot be checked now; try again later", files.ErrAddonAccessUnavailable),
	fixed(http.StatusForbidden, "forbidden", "only an administrator may change the shared skills", files.ErrNotAdmin),
	verbatim(http.StatusBadRequest, typeInvalid, "", files.ErrBadSkill),
	fixed(http.StatusConflict, typeConflict, "project skills are off while this folder has other writers", files.ErrProjectSkillsBlocked),
	fixed(http.StatusBadRequest, typeInvalid, "the path has a name that is not allowed", workspace.ErrBadName),
	fixed(http.StatusConflict, typeConflict, "something with that name exists already", workspace.ErrExists),
	fixed(http.StatusRequestEntityTooLarge, typeInvalid, "the file is too large", workspace.ErrTooLarge),
	fixed(http.StatusBadRequest, typeInvalid, "that cannot be done to this path", workspace.ErrInvalid),
	fixed(http.StatusConflict, typeConflict, "later changes conflict with this undo", workspace.ErrConflict),
	fixed(http.StatusConflict, "folder_shared", "this folder or a folder in it is shared; stop sharing it before you move it there", workspace.ErrSharedMove),
	verbatim(http.StatusConflict, typeConflict, "files: ", files.ErrSkillExists),
	sentinelText(http.StatusRequestEntityTooLarge, typeInvalid, skills.ErrPackLimit),
	sentinelText(http.StatusBadRequest, typeInvalid, skills.ErrPackBad),
	sentinelText(http.StatusRequestEntityTooLarge, typeInvalid, files.ErrArchiveLimit),
	sentinelText(http.StatusBadRequest, typeInvalid, files.ErrArchiveBad),
	sentinelText(http.StatusBadRequest, typeInvalid, files.ErrArchiveUnsupported),
	sentinelText(http.StatusRequestTimeout, typeInvalid, files.ErrArchiveTimeout),
	verbatim(http.StatusConflict, typeFilesOff, "", files.ErrUnavailable),
	verbatim(http.StatusConflict, typeFilesOff, "", files.ErrNoPurge),
}

// failFile maps a workspace error to a response.
func failFile(c echo.Context, err error) error {
	// The server's body limit fails the read of an upload with a 413 of its own.
	var httpErr *echo.HTTPError
	if errors.As(err, &httpErr) && httpErr.Code == http.StatusRequestEntityTooLarge {
		err = workspace.ErrTooLarge
	}
	return mapErr(c, err, fileRules, func(c echo.Context, err error) error {
		xlog.Error("studio: files request failed", "path", c.Request().URL.Path, "error", err)
		return fail(c, http.StatusInternalServerError, typeServerError, "the request failed")
	})
}

func (fc fileCall) node(n workspace.Node) schema.ChatsFile {
	rel := fc.f.Rel(fc.p, n.Path)
	return schema.ChatsFile{
		Path: rel, Name: n.Name, Kind: string(n.Kind), Size: n.Size, Version: n.Version, Rev: n.Rev,
		ConflictOf: fc.f.Rel(fc.p, n.ConflictOf), Managed: files.Managed(rel),
	}
}

// abs resolves a path of the request. "/" is the home, which no call may delete or move.
func (fc fileCall) abs(rel string, allowHome bool) (string, error) {
	if rel == "" {
		rel = "/"
	}
	abs, err := fc.f.Abs(fc.p, rel)
	if err != nil {
		return "", err
	}
	if !allowHome && fc.f.Rel(fc.p, abs) == "/" {
		return "", workspace.ErrInvalid
	}
	return abs, nil
}

// ListFiles lists a folder.
// @Summary List a folder of your files.
// @Tags chats
// @Param path query string false "folder inside your home; default /"
// @Success 200 {object} schema.ChatsFileList "The folder's entries, sorted by name, each with when it last changed; managed marks the folders LocalAI manages; max_file_size is the largest upload the server takes"
// @Failure 409 {object} schema.ErrorResponse "Files are off on this server"
// @Router /api/chats/files [get]
func (h *Handlers) ListFiles(c echo.Context) error {
	if ref, remote, err := h.remoteRef(c); remote {
		if err != nil {
			return err
		}
		return h.listRemote(c, ref)
	}
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	abs, err := fc.abs(c.QueryParam("path"), true)
	if err != nil {
		return failFile(c, err)
	}
	if fc.f.Rel(fc.p, abs) == "/" {
		// The settings files that are still at the top of the home move
		// into LocalAI/ before the user sees the folder.
		h.svc.WellKnown().AdoptTopLevelFiles(c.Request().Context(), fc.p)
	}
	kids, err := fc.f.Store().List(c.Request().Context(), fc.a, abs)
	if err != nil {
		return failFile(c, err)
	}
	out := schema.ChatsFileList{Path: fc.f.Rel(fc.p, abs), Entries: make([]schema.ChatsFile, 0, len(kids)), MaxFileSize: fc.f.MaxFileSize()}
	for _, k := range kids {
		e := fc.node(k)
		if !k.Modified.IsZero() {
			m := k.Modified
			e.Modified = &m
		}
		out.Entries = append(out.Entries, e)
	}
	return c.JSON(http.StatusOK, out)
}

// inlineTypes may be shown by the browser. Everything else is a download, and
// is served as opaque bytes, so a file a user writes cannot run as a page.
var inlineTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"application/pdf": true, "text/plain": true,
	"audio/mpeg": true, "audio/wav": true, "audio/ogg": true, "video/mp4": true, "video/webm": true, "video/quicktime": true,
}

// videoTypes fixes the type of the video files a background may use. The
// system mime table may not know them, and a video without its type does not
// play.
var videoTypes = map[string]string{".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime"}

// GetFileContent downloads a file.
// @Summary Download a file.
// @Description Files are served as downloads. With inline=1 an image, PDF, plain text, audio or video is shown by the browser instead. Ranges are supported. The ETag names the content, so a client that sends it in If-None-Match gets 304 while the file is unchanged.
// @Tags chats
// @Param path query string true "file inside your home"
// @Param inline query int false "1 to show a safe type in the browser"
// @Produce application/octet-stream
// @Success 200 {file} binary "The file"
// @Success 304 "The content matches If-None-Match"
// @Router /api/chats/files/content [get]
func (h *Handlers) GetFileContent(c echo.Context) error {
	if ref, remote, err := h.remoteRef(c); remote {
		if err != nil {
			return err
		}
		return h.contentRemote(c, ref)
	}
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	abs, err := fc.abs(c.QueryParam("path"), false)
	if err != nil {
		return failFile(c, err)
	}
	r, n, err := fc.f.Store().Open(c.Request().Context(), fc.a, abs)
	if err != nil {
		return failFile(c, err)
	}
	defer func() { _ = r.Close() }()
	ct := videoTypes[strings.ToLower(path.Ext(n.Name))]
	if ct == "" {
		ct = mime.TypeByExtension(path.Ext(n.Name))
	}
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	if ct == "" {
		var err error
		if ct, err = sniffType(r); err != nil {
			return fail(c, http.StatusInternalServerError, "server_error", "the file could not be read")
		}
	}
	disposition := "attachment"
	if inlineTypes[ct] {
		if c.QueryParam("inline") == "1" {
			disposition = "inline"
		}
	} else {
		ct = "application/octet-stream"
	}
	res := c.Response()
	res.Header().Set("Content-Type", ct)
	res.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": n.Name}))
	res.Header().Set("X-Content-Type-Options", "nosniff")
	res.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	// The browser may keep a copy, but asks before each use: the request passes
	// the permission checks above, and ServeContent answers 304 when the copy
	// still matches. The tag is the content hash, not the version: the same
	// address is another file for another user, and versions would collide.
	res.Header().Set("Cache-Control", "private, no-cache")
	if n.Blob != "" {
		res.Header().Set("ETag", `"`+n.Blob+`"`)
	}
	http.ServeContent(res, c.Request(), n.Name, time.Time{}, r)
	return nil
}

// sniffType detects the content type from the start of r and rewinds r. A
// reader that cannot rewind is an error: ServeContent would send the file from
// the wrong offset with status 200.
func sniffType(r io.ReadSeeker) (string, error) {
	head := make([]byte, 512)
	k, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	ct := http.DetectContentType(head[:k])
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return ct, nil
}

// PutFileContent uploads a file.
// @Summary Upload a file.
// @Description The request body is the file. A file that exists is replaced only when the upload says which version it started from (base); otherwise both are kept and the new one gets a conflict name, reported in conflict_of. overwrite=1 replaces without the check.
// @Tags chats
// @Param path query string true "file inside your home; missing folders are created"
// @Param base query int false "version of the existing file the upload started from"
// @Param overwrite query int false "1 to replace without the version check"
// @Accept application/octet-stream
// @Success 200 {object} schema.ChatsFile "The stored file"
// @Failure 413 {object} schema.ErrorResponse "The file is too large"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/files/content [put]
func (h *Handlers) PutFileContent(c echo.Context) error {
	if refuseRemoteWrite(c) {
		return nil
	}
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	abs, err := fc.abs(c.QueryParam("path"), false)
	if err != nil {
		return failFile(c, err)
	}
	opts := workspace.PutOptions{Overwrite: c.QueryParam("overwrite") == "1"}
	if b := c.QueryParam("base"); b != "" {
		v, perr := strconv.ParseInt(b, 10, 64)
		if perr != nil || v < 0 {
			return fail(c, http.StatusBadRequest, "invalid_request_error", "base must be a version number")
		}
		opts.BaseVersion = v
	}
	n, err := fc.f.Store().Put(c.Request().Context(), fc.a, abs, c.Request().Body, opts)
	if err != nil && !errors.Is(err, workspace.ErrCommitted) {
		return failFile(c, err)
	}
	fc.f.Written(c.Request().Context(), n, fc.p)
	return c.JSON(http.StatusOK, fc.node(n))
}

// CreateFolder creates a folder.
// @Summary Create a folder.
// @Tags chats
// @Param request body schema.ChatsFolderRequest true "the folder"
// @Success 200 {object} schema.ChatsFile "The folder"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/files/folders [post]
func (h *Handlers) CreateFolder(c echo.Context) error {
	if refuseRemoteWrite(c) {
		return nil
	}
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	var req schema.ChatsFolderRequest
	if err := c.Bind(&req); err != nil || req.Path == "" {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "path is required")
	}
	abs, err := fc.abs(req.Path, false)
	if err != nil {
		return failFile(c, err)
	}
	n, err := fc.f.Store().Mkdir(c.Request().Context(), fc.a, abs)
	if err != nil && !errors.Is(err, workspace.ErrCommitted) {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, fc.node(n))
}

// MoveFile moves or renames a file or folder.
// @Summary Move or rename a file or folder.
// @Tags chats
// @Param request body schema.ChatsMoveRequest true "from and to"
// @Success 200 {object} schema.ChatsFile "The moved entry"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 409 {object} schema.ErrorResponse "A shared folder, or a folder with a shared folder in it, would move into another home or into a folder that LocalAI manages (LocalAI, Chats, Memory, pages or a .skills folder). Stop sharing it first."
// @Router /api/chats/files/move [post]
func (h *Handlers) MoveFile(c echo.Context) error {
	if refuseRemoteWrite(c) {
		return nil
	}
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	var req schema.ChatsMoveRequest
	if err := c.Bind(&req); err != nil || req.From == "" || req.To == "" {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "from and to are required")
	}
	from, err := fc.abs(req.From, false)
	if err != nil {
		return failFile(c, err)
	}
	to, err := fc.abs(req.To, false)
	if err != nil {
		return failFile(c, err)
	}
	n, err := fc.f.Store().Move(c.Request().Context(), fc.a, from, to)
	if err != nil && !errors.Is(err, workspace.ErrCommitted) {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, fc.node(n))
}

// DeleteFile moves a file or folder to the Trash.
// @Summary Delete a file or folder.
// @Description Nothing is erased: the deletion is a change that the Trash lists and undo restores.
// @Tags chats
// @Param path query string true "file or folder inside your home"
// @Success 200 {object} map[string]bool "deleted"
// @Router /api/chats/files [delete]
func (h *Handlers) DeleteFile(c echo.Context) error {
	if refuseRemoteWrite(c) {
		return nil
	}
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	abs, err := fc.abs(c.QueryParam("path"), false)
	if err != nil {
		return failFile(c, err)
	}
	if err := fc.f.Store().Delete(c.Request().Context(), fc.a, abs); err != nil {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, map[string]bool{"deleted": true})
}

// Trash lists deletions that can be undone.
// @Summary List the Trash.
// @Tags chats
// @Success 200 {object} schema.ChatsTrash "Deletions that nobody has undone, newest first"
// @Router /api/chats/files/trash [get]
func (h *Handlers) Trash(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	entries, err := fc.f.Trash(c.Request().Context(), fc.p, intParam(c, "limit", 100, 500))
	if err != nil {
		return failFile(c, err)
	}
	out := schema.ChatsTrash{Entries: make([]schema.ChatsTrashEntry, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, schema.ChatsTrashEntry{ChatsTrashPageEntry: trashPageEntry(e), Files: e.Files, Folders: e.Dirs, Bytes: e.Bytes})
	}
	// A store that cannot count leaves the totals at zero; the list stays.
	if t, err := fc.f.EmptyTrash(c.Request().Context(), fc.p, true); err == nil {
		out.Totals = trashTotals(t)
	}
	return c.JSON(http.StatusOK, out)
}

func trashPageEntry(e files.TrashEntry) schema.ChatsTrashPageEntry {
	return schema.ChatsTrashPageEntry{Rev: e.Rev, Title: e.Title, At: e.At, Paths: e.Paths}
}

// @Summary Count visible deletion revisions in your Trash.
// @Tags chats
// @Success 200 {object} schema.ChatsTrashCount
// @Failure 503 {object} schema.ErrorResponse "Trash index not ready"
// @Router /api/chats/files/trash/count [get]
func (h *Handlers) TrashCount(c echo.Context) error {
	fc, ok := h.fileScope(c)
	if !ok {
		return nil
	}
	count, err := fc.f.TrashCount(c.Request().Context(), fc.p)
	if err != nil {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, schema.ChatsTrashCount{Count: count})
}

// An omitted parameter selects the default. Do not silently interpret an
// invalid revision as a request for a whole-home preview.
func trashNumber(c echo.Context, key string, def, min int64) (int64, bool) {
	if !c.QueryParams().Has(key) {
		return def, true
	}
	n, err := strconv.ParseInt(c.QueryParam(key), 10, 64)
	return n, err == nil && n >= min
}

// @Summary List a page of visible deletion revisions, newest first, without sizes.
// @Tags chats
// @Param before query int false "Exclusive revision cursor; omit or use 0 for newest"
// @Param limit query int false "Page size (1–500; default 100)"
// @Success 200 {object} schema.ChatsTrashPage
// @Failure 400 {object} schema.ErrorResponse "Invalid cursor or limit"
// @Failure 503 {object} schema.ErrorResponse "Trash index not ready"
// @Router /api/chats/files/trash/entries [get]
func (h *Handlers) TrashEntries(c echo.Context) error {
	fc, ok := h.fileScope(c)
	if !ok {
		return nil
	}
	before, ok := trashNumber(c, "before", 0, 0)
	if !ok {
		return fail(c, http.StatusBadRequest, typeInvalid, "before must be a non-negative revision")
	}
	limit, ok := trashNumber(c, "limit", 100, 1)
	if !ok || limit > files.MaxTrashPage {
		return fail(c, http.StatusBadRequest, typeInvalid, "limit must be between 1 and 500")
	}
	entries, next, err := fc.f.TrashPage(c.Request().Context(), fc.p, before, int(limit))
	if err != nil {
		return failFile(c, err)
	}
	out := schema.ChatsTrashPage{Entries: make([]schema.ChatsTrashPageEntry, 0, len(entries)), NextCursor: next}
	for _, e := range entries {
		out.Entries = append(out.Entries, trashPageEntry(e))
	}
	return c.JSON(http.StatusOK, out)
}

// @Summary Preview what permanent deletion would remove from your Trash.
// @Tags chats
// @Param rev query int false "Deletion revision; omit for the whole home"
// @Success 200 {object} schema.ChatsTrashTotals
// @Failure 400 {object} schema.ErrorResponse "Invalid revision"
// @Failure 404 {object} schema.ErrorResponse "Revision not in your Trash"
// @Router /api/chats/files/trash/preview [get]
func (h *Handlers) TrashPreview(c echo.Context) error {
	fc, ok := h.fileScope(c)
	if !ok {
		return nil
	}
	rev, ok := trashNumber(c, "rev", 0, 1)
	if !ok {
		return fail(c, http.StatusBadRequest, typeInvalid, "rev must be a positive number")
	}
	counts, err := fc.f.TrashPreview(c.Request().Context(), fc.p, rev)
	if err != nil {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, trashTotals(counts))
}

func trashTotals(t workspace.PurgeCount) schema.ChatsTrashTotals {
	return schema.ChatsTrashTotals{Files: t.Files, Folders: t.Dirs, Bytes: t.Bytes}
}

// EmptyTrash deletes everything in the Trash for good.
// @Summary Empty the Trash.
// @Description Permanently deletes every file and folder in your Trash, with their older versions, and frees the space. It cannot be undone. It touches only your own Trash. The agent tools cannot do this; it is an action of the person.
// @Tags chats
// @Success 200 {object} schema.ChatsTrashTotals "What was removed"
// @Router /api/chats/files/trash [delete]
func (h *Handlers) EmptyTrash(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	t, err := fc.f.EmptyTrash(c.Request().Context(), fc.p, false)
	if err != nil {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, trashTotals(t))
}

// PurgeTrashEntry deletes one item of the Trash for good.
// @Summary Delete one item of the Trash permanently.
// @Description Permanently deletes the files and folders that one change set deleted, by the revision that the Trash lists. It cannot be undone. A revision that is not in your Trash is 404.
// @Tags chats
// @Param rev path int true "revision of the Trash entry"
// @Success 200 {object} schema.ChatsTrashTotals "What was removed"
// @Failure 400 {object} schema.ErrorResponse "The revision is not a number"
// @Failure 404 {object} schema.ErrorResponse "Not in your Trash"
// @Router /api/chats/files/trash/{rev} [delete]
func (h *Handlers) PurgeTrashEntry(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	rev, err := strconv.ParseInt(c.Param("rev"), 10, 64)
	if err != nil || rev <= 0 {
		return fail(c, http.StatusBadRequest, typeInvalid, "rev must be a positive number")
	}
	t, err := fc.f.PurgeTrashEntry(c.Request().Context(), fc.p, rev)
	if err != nil {
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, trashTotals(t))
}

// ExtractFile extracts an archive of your files.
// @Summary Extract an archive into a folder of your files.
// @Description Reads a zip, tar (also tar.gz, tar.bz2, tar.xz, tar.zst and others) or, when an administrator allows it, 7z or RAR archive from your files and writes its files into a folder, as one change set that undo takes back whole. Without dest the folder is new, next to the archive, named like it without the extension ("name 2" when taken). A name that is taken in dest keeps the existing file; the new content is saved next to it as a copy and listed in conflicts. Symbolic links, hard links and devices are skipped and listed. Nested archives are written as plain files. The limits (bytes, entries, size of one file, time) are counted on what is really read, and an archive over a limit writes nothing: 413, or 408 for the time limit. A path that leaves the destination refuses the archive (400).
// @Tags chats
// @Param request body schema.ChatsExtractRequest true "the archive and, optionally, the folder"
// @Success 200 {object} schema.ChatsExtractResponse "The folder, the change set and what was skipped"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid, or the archive is damaged or not supported"
// @Failure 409 {object} schema.ErrorResponse "dest is a file, or files are off"
// @Failure 413 {object} schema.ErrorResponse "The archive expands past a limit"
// @Failure 408 {object} schema.ErrorResponse "The extraction ran past its time limit"
// @Router /api/chats/files/extract [post]
func (h *Handlers) ExtractFile(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	var req schema.ChatsExtractRequest
	if err := c.Bind(&req); err != nil || req.Path == "" {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "path is required")
	}
	if _, err := fc.abs(req.Path, false); err != nil {
		return failFile(c, err)
	}
	res, err := fc.f.Extract(c.Request().Context(), fc.p, req.Path, req.Dest, h.svc.ExtractLimits())
	if err != nil {
		return failFile(c, err)
	}
	out := schema.ChatsExtractResponse{Dest: res.Dest, Rev: res.Rev, Files: res.Files, Folders: res.Folders, Bytes: res.Bytes, SkippedCount: res.SkippedCount}
	for _, s := range res.Skipped {
		out.Skipped = append(out.Skipped, schema.ChatsExtractSkipped{Path: s.Path, Reason: s.Reason})
	}
	for _, k := range res.Conflicts {
		out.Conflicts = append(out.Conflicts, schema.ChatsExtractConflict{Path: k.Path, Reason: k.Reason, Kept: k.Kept})
	}
	return c.JSON(http.StatusOK, out)
}

// UndoFiles undoes a change set.
// @Summary Undo a change.
// @Description Restores what a change set changed, as a new change. When later changes conflict, nothing changes and the answer is 409, unless skip_conflicts is set: then the rest is restored and the conflicts are listed.
// @Tags chats
// @Param request body schema.ChatsUndoRequest true "the revision"
// @Success 200 {object} schema.ChatsUndoResponse "The new revision and any conflicts that were skipped"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 409 {object} schema.ErrorResponse "The state of the server does not allow it (a feature that is off, or a conflict)"
// @Router /api/chats/files/undo [post]
func (h *Handlers) UndoFiles(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	var req schema.ChatsUndoRequest
	if err := c.Bind(&req); err != nil || req.Rev <= 0 {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "rev is required")
	}
	cs, conflicts, err := fc.f.Store().Undo(c.Request().Context(), fc.a, req.Rev, workspace.UndoOptions{SkipConflicts: req.SkipConflicts})
	out := schema.ChatsUndoResponse{Rev: cs.Rev}
	for _, k := range conflicts {
		out.Conflicts = append(out.Conflicts, schema.ChatsFileConflict{Path: fc.f.Rel(fc.p, k.Path), Reason: k.Reason})
	}
	if err != nil {
		if errors.Is(err, workspace.ErrConflict) {
			return c.JSON(http.StatusConflict, out)
		}
		return failFile(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

// FileHistory lists change sets.
// @Summary List the changes to your files.
// @Tags chats
// @Param path query string false "folder or file inside your home; default /"
// @Param limit query int false "most entries to return (default 50, at most 200)"
// @Success 200 {object} schema.ChatsHistory "Change sets, newest first"
// @Router /api/chats/files/history [get]
func (h *Handlers) FileHistory(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	abs, err := fc.abs(c.QueryParam("path"), true)
	if err != nil {
		return failFile(c, err)
	}
	hist, err := fc.f.Store().History(c.Request().Context(), fc.a, workspace.HistoryQuery{Path: abs, Limit: intParam(c, "limit", 50, 200)})
	if err != nil {
		return failFile(c, err)
	}
	out := schema.ChatsHistory{Entries: make([]schema.ChatsHistoryEntry, 0, len(hist))}
	for _, cs := range hist {
		e := schema.ChatsHistoryEntry{Rev: cs.Rev, Title: cs.Title, Kind: string(cs.Kind), Chat: cs.ChatID, At: cs.CreatedAt}
		for _, op := range cs.Ops {
			o := schema.ChatsFileOp{Kind: string(op.Kind), Path: fc.f.Rel(fc.p, op.NewPath)}
			if op.Kind == workspace.OpDelete {
				o.Path = fc.f.Rel(fc.p, op.OldPath)
			}
			if op.Kind == workspace.OpMove {
				o.From = fc.f.Rel(fc.p, op.OldPath)
			}
			e.Ops = append(e.Ops, o)
		}
		out.Entries = append(out.Entries, e)
	}
	return c.JSON(http.StatusOK, out)
}

// SearchFiles searches your files.
// @Summary Search your files.
// @Description Finds files by name, lines inside text files and lines of the text of PDF, Word, Excel and PowerPoint files that contain the query, ignoring case. Only what you can read is searched. A document hit has document true and its page, sheet or slide; indexing counts the documents whose text is still being read. Text files over 1 MiB and other binary files are found by name only.
// @Tags chats
// @Param q query string true "text to find"
// @Param path query string false "search only below this folder; default /"
// @Param limit query int false "most hits to return (default 50, at most 200)"
// @Success 200 {object} schema.ChatsSearchResult "Name matches first, then lines"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/files/search [get]
func (h *Handlers) SearchFiles(c echo.Context) error {
	fc, ok := h.files(c)
	if !ok {
		return nil
	}
	q := strings.TrimSpace(c.QueryParam("q"))
	if q == "" {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "q is required")
	}
	res, err := fc.f.Search(c.Request().Context(), fc.p, q, c.QueryParam("path"), intParam(c, "limit", 50, 200))
	if err != nil {
		return failFile(c, err)
	}
	out := schema.ChatsSearchResult{Hits: make([]schema.ChatsSearchHit, 0, len(res.Hits)), Indexing: res.Indexing, Limited: res.Limited}
	for _, hit := range res.Hits {
		h := schema.ChatsSearchHit{Path: hit.Path, Kind: string(hit.Kind), Line: hit.Line, Snippet: hit.Snippet, Document: hit.Document}
		switch hit.Section.Kind {
		case extract.SectionPage:
			h.Page, _ = strconv.Atoi(hit.Section.Name)
		case extract.SectionSlide:
			h.Slide, _ = strconv.Atoi(hit.Section.Name)
		case extract.SectionSheet:
			h.Sheet = hit.Section.Name
		}
		out.Hits = append(out.Hits, h)
	}
	return c.JSON(http.StatusOK, out)
}
