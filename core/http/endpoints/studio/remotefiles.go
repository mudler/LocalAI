package studio

import (
	"context"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/p2pshare"
)

// RemoteFiles reads the shares that paired LocalAI instances offer and this
// one mounted. A mount is read-only: there is no call that writes. A ref is
// "<peer>:<share>".
type RemoteFiles interface {
	ListRemote(ctx context.Context, ref, dir string) (p2pshare.Listing, error)
	FetchRemote(ctx context.Context, ref, file string) (p2pshare.Fetched, error)
}

// WithRemoteFiles lets the files routes read mounted remote shares with the
// remote parameter. Without it the parameter is refused.
func WithRemoteFiles(r RemoteFiles) HandlerOption {
	return func(h *Handlers) { h.remote = r }
}

// remoteList is the answer of GET /api/chats/files?remote=: the list of a
// folder, and where it came from.
type remoteList struct {
	schema.ChatsFileList
	Remote remoteInfo `json:"remote"`
}

type remoteInfo struct {
	Ref      string `json:"ref"`
	ReadOnly bool   `json:"read_only"`
	// Stale says that the owner could not be reached and the cache answered.
	Stale bool `json:"stale,omitempty"`
	// Relayed warns that the path to the owner is a relay: a bulk transfer
	// needs a direct connection.
	Relayed bool   `json:"relayed,omitempty"`
	Warning string `json:"warning,omitempty"`
}

const relayWarning = "the only path to the owner is a relay; downloading files needs a direct connection"

// remoteRules maps the errors of a remote share.
var remoteRules = []errRule{
	fixed(http.StatusNotFound, typeNotFound, "not found", p2pshare.ErrNotFound),
	fixed(http.StatusNotFound, "share_revoked", "the owner no longer offers this share", p2pshare.ErrRevoked),
	fixed(http.StatusBadGateway, "owner_offline", "the owner is not reachable and nothing is cached", p2pshare.ErrOffline),
	fixed(http.StatusConflict, "relayed_path", "bulk transfer needs a direct connection to the owner; the only path is relayed", p2pshare.ErrRelayed),
	fixed(http.StatusBadGateway, "file_changed", "the file changed during the transfer; try again", p2pshare.ErrChanged),
	fixed(http.StatusBadRequest, typeInvalid, "that cannot be done to this path", p2pshare.ErrInvalid),
}

func failRemote(c echo.Context, err error) error {
	return mapErr(c, err, remoteRules, func(c echo.Context, err error) error {
		xlog.Error("studio: remote files request failed", "path", c.Request().URL.Path, "error", err)
		return fail(c, http.StatusInternalServerError, typeServerError, "the request failed")
	})
}

// serveRemote answers a request that names a remote share with serve, and
// reports whether it did. A remote share is for administrators: it is a mount
// of the instance, not of one user.
func (h *Handlers) serveRemote(c echo.Context, serve func(echo.Context, string) error) (bool, error) {
	ref := c.QueryParam("remote")
	if ref == "" {
		return false, nil
	}
	if u := auth.GetUser(c); u != nil && u.Role != auth.RoleAdmin {
		return true, fail(c, http.StatusNotFound, typeNotFound, "not found")
	}
	if h.remote == nil {
		return true, fail(c, http.StatusConflict, "remote_off", "file sharing between instances is not available on this server")
	}
	return true, serve(c, ref)
}

// refuseRemoteWrite keeps a write away from the remote parameter: a mounted
// share is read-only, and a write must not fall through to the user's home.
func refuseRemoteWrite(c echo.Context) bool {
	if c.QueryParam("remote") == "" {
		return false
	}
	_ = fail(c, http.StatusForbidden, "read_only", "a remote share is read-only")
	return true
}

func (h *Handlers) listRemote(c echo.Context, ref string) error {
	dir := c.QueryParam("path")
	l, err := h.remote.ListRemote(c.Request().Context(), ref, dir)
	if err != nil {
		return failRemote(c, err)
	}
	base := "/" + strings.TrimPrefix(path.Clean("/"+dir), "/")
	out := remoteList{
		ChatsFileList: schema.ChatsFileList{Path: base, Entries: make([]schema.ChatsFile, 0, len(l.Entries))},
		Remote:        remoteInfo{Ref: ref, ReadOnly: true, Stale: l.Stale, Relayed: l.Relayed},
	}
	if l.Relayed {
		out.Remote.Warning = relayWarning
	}
	for _, e := range l.Entries {
		f := schema.ChatsFile{Path: path.Join(base, e.Name), Name: e.Name, Kind: e.Kind, Size: e.Size}
		if !e.Modified.IsZero() {
			m := e.Modified
			f.Modified = &m
		}
		out.Entries = append(out.Entries, f)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, out)
}

func (h *Handlers) contentRemote(c echo.Context, ref string) error {
	f, err := h.remote.FetchRemote(c.Request().Context(), ref, c.QueryParam("path"))
	if err != nil {
		return failRemote(c, err)
	}
	r, err := os.Open(f.Path)
	if err != nil {
		return failRemote(c, err)
	}
	defer func() { _ = r.Close() }()
	name := f.Entry.Name
	// A file of another instance is never shown by the browser: it is a
	// download of opaque bytes, and a page of the other owner cannot run here.
	res := c.Response()
	res.Header().Set("Content-Type", "application/octet-stream")
	res.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	res.Header().Set("X-Content-Type-Options", "nosniff")
	res.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if f.Stale {
		res.Header().Set("X-Remote-Stale", "1")
	}
	if f.Relayed {
		res.Header().Set("X-Remote-Warning", relayWarning)
	}
	http.ServeContent(res, c.Request(), name, time.Time{}, r)
	return nil
}
