// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const (
	featureChats = "chats"
	// featureAddons is the value of auth.FeatureAddons.
	featureAddons = "addons"
	// actOpTimeout bounds the host operations that copy one file.
	actOpTimeout = 10 * time.Minute
	// materializeTimeout is only the backstop of workspace.materialize: how
	// long to wait for the tree is the add-on's choice, which ends the request
	// by its own deadline. A shorter value here would cut a limit that an
	// administrator of the add-on set.
	materializeTimeout = contract.ActTimeout
	// commitTimeout is the backstop of workspace.commit. The time follows the
	// number of files of the layer. A layer that needs longer is never saved,
	// and the add-on sends all of it again at the next call, which then waits
	// for the whole limit too, whatever its command is.
	commitTimeout = contract.ActTimeout
	// upperName is the archive an add-on leaves in its data directory.
	upperName    = "upper.tar"
	maxMounts    = 16
	maxOwnRevs   = 4096
	maxChangeSet = 1000
	// maxPaths bounds the paths of one partial materialize.
	maxPaths = 2000
	// maxCopyBytes bounds one file moved by export or import.
	maxCopyBytes = 256 << 20
)

// WorkspaceHost is the host side of the workspace operations. Principal maps
// the actor of the live request to the user whose files are used; DataDir is
// the data directory of an add-on, the only place an operation reads or
// writes on disk.
type WorkspaceHost struct {
	Store     workspace.Store
	Principal func(contract.Actor) string
	DataDir   func(addonID string) string
	// Access resolves what a call may reach. For chatID "" (a call that no
	// chat made: an add-on page, the web interface) it is the user's whole
	// home, as the Files page is. For a chat it is the chat's access: fenced
	// to the agent's folder and the chat folder when the chat's agent has a
	// folder. An error refuses the call; it never falls back to the home.
	Access func(ctx context.Context, principal, chatID string) (session.Access, error)
	// Chat maps the resource of an action request that carries no chat
	// binding (an older frontend forwarded it) to the chat of the user: an
	// action tool always works for one chat, and its resource is the key of
	// that chat. "" (or a nil Chat) means no chat, and the call is refused.
	Chat func(ctx context.Context, principal, resourceID string) string
	// Outputs opens a file that a tool published to the chat (a chat file,
	// outside the user's folders). ok is false when the path is not one of
	// those, and the path is then resolved as any other. The actor names the
	// user and the chat of the call, so only the files of that chat open: a
	// call that no chat made, or a path of another chat or user, is refused.
	// A nil Outputs leaves such paths unreachable, as before.
	Outputs func(ctx context.Context, a workspace.Actor, guest string) (rc io.ReadCloser, size int64, ok bool, err error)
	// ChatFolder returns the workspace path of the folder of a chat of the
	// user (Chats/<folder>/), and makes it when it is missing. A chat of
	// another user, a chat that may keep no file (incognito) or an error
	// refuses the call. A nil ChatFolder refuses every import into a chat
	// folder.
	ChatFolder func(ctx context.Context, principal, chatID string) (string, error)
	// ChatFilesChanged tells the clients of a chat that its files changed,
	// after an import into its folder. It may be nil.
	ChatFilesChanged func(ctx context.Context, principal, chatID string)
}

// errNoChat is the refusal of a call whose chat the host cannot resolve: the
// chat is gone, its agent's folder is missing, or the binding names another
// user. It says nothing more, and the call never runs user-wide instead.
var errNoChat = fmt.Errorf("%w: the chat of this call is not available", ErrBadRequest)

// principal maps the actor to the owner of the files. An empty answer from
// Principal means the actor has no files here; the operation is refused
// instead of falling back to some other user's home.
func (h *WorkspaceHost) principal(c Call) (string, error) {
	p := h.Principal(c.Actor)
	if p == "" {
		return "", fmt.Errorf("%w: no files for this user", ErrBadRequest)
	}
	return p, nil
}

// access is what the call may reach: the access of the chat the live request
// was made for, or the user's whole home for a request that no chat made.
func (h *WorkspaceHost) access(ctx context.Context, c Call) (session.Access, error) {
	p, err := h.principal(c)
	if err != nil {
		return session.Access{}, err
	}
	chat := ""
	switch {
	case c.ChatID != "":
		if c.ChatPrincipal != p {
			return session.Access{}, errNoChat
		}
		chat = c.ChatID
	case c.Scope == "act" && c.ResourceID != "":
		if h.Chat != nil {
			chat = h.Chat(ctx, p, c.ResourceID)
		}
		if chat == "" {
			return session.Access{}, errNoChat
		}
	}
	x, err := h.Access(ctx, p, chat)
	switch {
	case err != nil && chat != "":
		return session.Access{}, errNoChat
	case err != nil:
		return session.Access{}, fmt.Errorf("%w: files are not available", ErrBadRequest)
	}
	return x, nil
}

// target maps a path the add-on names to a workspace path of the access, and
// says whether the access may write there.
//
// A chat's call takes the path forms of the chat's file tools
// (session.Place.Resolve), because the model that names the path was told
// those: "/workspace/home/x", "/x" and "x" are x in the primary folder (the
// user's home, or the agent's folder), and "/workspace/<name>/x" is x in
// another place of the chat. A real folder "workspace" of the primary folder
// is therefore /workspace/home/workspace.
//
// A call that no chat made comes from a page, which names files as the Files
// page lists them, so every path is a path of the home as it is written.
//
// In both, a parent reference, NUL or a control character is refused; an
// encoded or look-alike separator is part of a name.
func target(x session.Access, p string) (abs string, write bool, err error) {
	pl := x.Place()
	if guestPaths(x) {
		t, err := pl.Resolve(p)
		if err != nil {
			return "", false, err
		}
		return t.Abs, t.Write, nil
	}
	primary := pl.Primary()
	if primary == "" {
		return "", false, workspace.ErrNotFound
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	segs, err := workspace.SplitPath(p)
	if err != nil {
		return "", false, err
	}
	return primary + strings.TrimSuffix(workspace.JoinPath(segs), "/"), pl.PrimaryWritable(), nil
}

// guestPaths reports whether the paths of the access are those of a chat.
func guestPaths(x session.Access) bool { return x.Scoped() || x.Actor().ChatID != "" }

// mountPath turns a workspace path back into the terms of the add-on's mounts:
// a path of the primary folder ("/" is the folder), or the guest path of
// another place of the chat (/workspace/chat/x). It never names the user's
// home or another folder by its workspace path.
func mountPath(x session.Access, abs string) string {
	if r := x.Place().Rel(abs); r != "" {
		return r
	}
	if g, ok := x.Place().Guest(abs); ok {
		return g
	}
	return ""
}

// addonPath is the path of abs that target takes back. It is mountPath, but
// for a real folder "workspace" of the primary folder in a chat: target reads
// /workspace/... as a place of the chat, so that folder is spelled in full.
func addonPath(x session.Access, abs string) string {
	r := mountPath(x, abs)
	if guestPaths(x) && x.Place().Rel(abs) != "" && (r == session.GuestRoot || strings.HasPrefix(r, session.GuestRoot+"/")) {
		return session.GuestRoot + "/" + session.GuestHome + r
	}
	return r
}

type mountArg struct {
	Path  string `json:"path"`
	At    string `json:"at"`
	Write bool   `json:"write"`
}

// view builds the view of the folders the add-on asks for, inside the access.
// When a scoped chat's add-on mounts its "/" at home, the host adds the chat
// folder at chat, so the add-on sees the layout of the chat without a change.
func (h *WorkspaceHost) view(ctx context.Context, x session.Access, mounts []mountArg) (workspace.View, error) {
	if len(mounts) == 0 || len(mounts) > maxMounts {
		return workspace.View{}, fmt.Errorf("%w: mounts must hold 1 to %d folders", ErrBadRequest, maxMounts)
	}
	reqs := make([]workspace.MountRequest, 0, len(mounts)+1)
	homeAsked, homeWrite, chatTaken := false, false, false
	for _, m := range mounts {
		abs, write, err := target(x, m.Path)
		if err != nil {
			return workspace.View{}, fmt.Errorf("%w: path of a mount", ErrBadRequest)
		}
		mode := workspace.ModeRead
		if m.Write && write {
			mode = workspace.ModeWrite
		}
		switch {
		case m.At == session.GuestChat:
			chatTaken = true
		case m.At == session.GuestHome && abs == x.Place().Primary():
			homeAsked, homeWrite = true, m.Write
		}
		reqs = append(reqs, workspace.MountRequest{Path: abs, At: m.At, Mode: mode})
	}
	if chat := x.Place().Chat(); x.Scoped() && homeAsked && !chatTaken && chat != "" {
		mode := workspace.ModeRead
		if homeWrite {
			mode = workspace.ModeWrite
		}
		reqs = append(reqs, workspace.MountRequest{Path: chat, At: session.GuestChat, Mode: mode})
	}
	v, err := x.SubView(ctx, h.Store, reqs)
	if err != nil {
		return workspace.View{}, workspaceErr(err)
	}
	return v, nil
}

// errReadOnly is the refusal of a write to a folder the call may only read.
var errReadOnly = fmt.Errorf("%w: the folder is read-only", ErrBadRequest)

// workspaceErr maps a store error to what the add-on may see: fixed text only.
func workspaceErr(err error) error {
	switch {
	case errors.Is(err, workspace.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, workspace.ErrBadName), errors.Is(err, workspace.ErrInvalid), errors.Is(err, session.ErrInvalid):
		return fmt.Errorf("%w: the folder is not available", ErrBadRequest)
	case errors.Is(err, workspace.ErrReadOnly):
		return errReadOnly
	}
	return err
}

// RegisterWorkspace registers the workspace.* operations: materialize builds
// the read-only view of some folders in the data directory of the add-on,
// commit takes the upper layer the add-on left there as one change set, and
// changes lists what changed after a revision. Everything runs with the access
// of the live request: the chat's, when a chat made it, else the user's. A nil
// host registers nothing.
func RegisterWorkspace(b *Broker, h *WorkspaceHost) error {
	if h == nil || h.Store == nil || h.Access == nil || h.Principal == nil || h.DataDir == nil {
		return nil
	}
	specs := []Spec{
		{Op: "workspace.materialize", Scope: "read", Feature: featureChats, Timeout: materializeTimeout, Handler: h.materialize},
		// One call commits twice when its sandbox is refreshed first: the
		// layer from before, then what its command wrote.
		{Op: "workspace.commit", Scope: "act", Feature: featureChats, Idempotent: true, PerArguments: true, Timeout: commitTimeout, Handler: h.commit},
		{Op: "workspace.export", Scope: "read", Feature: featureChats, Timeout: actOpTimeout, Handler: h.export},
		{Op: contract.WorkspaceExportChatOp, Scope: "read", Feature: featureChats, Timeout: actOpTimeout, Handler: h.exportChat},
		// The apply of a chat's write tool that declares chatFiles may import
		// too, into that chat's folder only (see importFile).
		{Op: "workspace.import", Scope: "act", Feature: featureChats, Timeout: actOpTimeout, ChatFiles: true, Handler: h.importFile},
		{Op: "workspace.changes", Scope: "read", Feature: featureChats, Handler: h.changes},
		// workspace.admin answers only for an administrator; for anyone else the
		// broker refuses it. An add-on uses it to guard a setting.
		{Op: "workspace.admin", Scope: "read", Feature: featureChats, Admin: true, Handler: func(context.Context, Call) (json.RawMessage, error) {
			return json.RawMessage(`{"admin":true}`), nil
		}},
	}
	for _, s := range specs {
		if err := b.Register(s); err != nil {
			return err
		}
	}
	return nil
}

func (h *WorkspaceHost) materialize(ctx context.Context, c Call) (json.RawMessage, error) {
	var a struct {
		Mounts []mountArg `json:"mounts"`
		Dir    string     `json:"dir"`
		// Paths, when set, are the only paths of the view to build, with the
		// folders above them: the add-on keeps a tree it built before and
		// asks for what changed.
		Paths []string `json:"paths"`
		// Key asks for the key of the content of the view (contract.
		// ViewKeyFeatureLevel). With no Dir nothing is built; with a Dir the
		// tree is built and the key is that of what it holds.
		Key bool `json:"key"`
	}
	if err := decodeArgs(c.Arguments, &a); err != nil {
		return nil, err
	}
	if len(a.Paths) > maxPaths || workspace.CheckViewPaths(a.Paths) != nil {
		return nil, fmt.Errorf("%w: paths must be clean relative paths, at most %d", ErrBadRequest, maxPaths)
	}
	if a.Key && a.Paths != nil {
		return nil, fmt.Errorf("%w: a key names a whole view, not some paths", ErrBadRequest)
	}
	if a.Key && a.Dir == "" {
		x, err := h.access(ctx, c)
		if err != nil {
			return nil, err
		}
		v, err := h.view(ctx, x, a.Mounts)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"viewKey": workspace.ViewKey(v)})
	}
	dir, err := h.dataDir(c.AddonID, a.Dir, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	x, err := h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	v, err := h.view(ctx, x, a.Mounts)
	if err != nil {
		return nil, err
	}
	// The store builds the tree through the opened folder, so a link that the
	// add-on plants inside it cannot send a file outside.
	rs, ok := h.Store.(workspace.RootStore)
	if !ok {
		return nil, errors.New("workspace: the store cannot build a tree in an open folder")
	}
	var rev int64
	if a.Paths != nil {
		ps, ok := h.Store.(workspace.RootPathStore)
		if !ok {
			return nil, errors.New("workspace: the store cannot build some paths of a tree")
		}
		rev, err = ps.MaterializeRootPaths(ctx, v, dir, a.Paths)
	} else {
		rev, err = rs.MaterializeRoot(ctx, v, dir)
	}
	if err != nil {
		return nil, workspaceErr(err)
	}
	if !a.Key {
		return json.Marshal(map[string]int64{"revision": rev})
	}
	// The store asks a gate again while it builds. A key is given only for a
	// view that did not change meanwhile, so that no tree is filed under the
	// key of a narrower one.
	x, err = h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	after, err := h.view(ctx, x, a.Mounts)
	if err != nil {
		return nil, err
	}
	key := workspace.ViewKey(v)
	if workspace.ViewKey(after) != key {
		return nil, fmt.Errorf("%w: the view changed while it was read", ErrBadRequest)
	}
	return json.Marshal(map[string]any{"revision": rev, "viewKey": key})
}

func (h *WorkspaceHost) commit(ctx context.Context, c Call) (json.RawMessage, error) {
	var a struct {
		Mounts []mountArg `json:"mounts"`
		Dir    string     `json:"dir"`
		Base   int64      `json:"base"`
		Title  string     `json:"title"`
		Own    []int64    `json:"own"`
	}
	if err := decodeArgs(c.Arguments, &a); err != nil {
		return nil, err
	}
	if len(a.Own) > maxOwnRevs || len(a.Title) > 200 {
		return nil, fmt.Errorf("%w: too many revisions or a long title", ErrBadRequest)
	}
	dir, err := h.dataDir(c.AddonID, a.Dir, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	// The add-on writes this file, so it could make it a link to any archive
	// of the host. Export and import refuse links for the same reason.
	f, err := dir.OpenFile(upperName, os.O_RDONLY|syscallNoFollow, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: no %s in the directory", ErrBadRequest, upperName)
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a file", ErrBadRequest, upperName)
	}
	x, err := h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	v, err := h.view(ctx, x, a.Mounts)
	if err != nil {
		return nil, err
	}
	// The actor of a chat's access names the chat, so the change set belongs
	// to that chat as a file tool's would: the chat lists the files the
	// command saved.
	cs, conflicts, err := h.Store.CommitUpper(ctx, v, x.Actor(), a.Base, workspace.ArchiveSource(f), workspace.UpperOptions{Title: a.Title, Own: a.Own})
	if err != nil {
		return nil, workspaceErr(err)
	}
	type conflict struct {
		Path   string `json:"path"`
		Reason string `json:"reason"`
		Kept   string `json:"kept,omitempty"`
	}
	out := struct {
		Revision  int64      `json:"revision"`
		Conflicts []conflict `json:"conflicts"`
	}{Revision: cs.Rev, Conflicts: []conflict{}}
	// The paths go back in the terms of the add-on's mounts, so it can join
	// them to its own view and name them to the model. A path outside every
	// mount is already a path of the view.
	rel := func(p string) string { return mountPath(x, p) }
	for _, k := range conflicts {
		x := conflict{Path: k.Path, Reason: k.Reason}
		if k.Reason != workspace.ReasonOutsideView {
			x.Path = rel(k.Path)
		}
		if k.Kept != "" {
			x.Kept = rel(k.Kept)
		}
		out.Conflicts = append(out.Conflicts, x)
	}
	return json.Marshal(out)
}

func (h *WorkspaceHost) changes(ctx context.Context, c Call) (json.RawMessage, error) {
	var a struct {
		Since int64 `json:"since"`
		Limit int   `json:"limit"`
		// Mounts, when set, scope the answer to a view: only the change sets
		// that touch it are listed, each with the paths it touched in the
		// terms of the view (see workspace.DeltaStore).
		Mounts []mountArg `json:"mounts"`
	}
	if err := decodeArgs(c.Arguments, &a); err != nil {
		return nil, err
	}
	if a.Limit <= 0 || a.Limit > maxChangeSet {
		a.Limit = maxChangeSet
	}
	x, err := h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	if len(a.Mounts) > 0 {
		if ds, ok := h.Store.(workspace.DeltaStore); ok {
			return h.changesOfView(ctx, ds, x, a.Mounts, a.Since, a.Limit)
		}
	}
	// The store lists only the change sets the access's actor may read: for
	// a scoped chat, none outside its folders.
	sets, err := h.Store.ChangesSince(ctx, x.Actor(), a.Since, a.Limit)
	if err != nil {
		return nil, workspaceErr(err)
	}
	type row struct {
		Revision int64  `json:"revision"`
		Title    string `json:"title"`
	}
	rows := make([]row, 0, len(sets))
	for _, s := range sets {
		rows = append(rows, row{Revision: s.Rev, Title: s.Title})
	}
	return json.Marshal(map[string]any{"changes": rows})
}

// changesOfView answers workspace.changes for the view the mounts name.
func (h *WorkspaceHost) changesOfView(ctx context.Context, ds workspace.DeltaStore, x session.Access, mounts []mountArg, since int64, limit int) (json.RawMessage, error) {
	v, err := h.view(ctx, x, mounts)
	if err != nil {
		return nil, err
	}
	d, err := ds.ViewDelta(ctx, v, since, limit)
	if err != nil {
		return nil, workspaceErr(err)
	}
	type row struct {
		Revision int64    `json:"revision"`
		Paths    []string `json:"paths"`
	}
	rows := make([]row, 0, len(d.Sets))
	for _, s := range d.Sets {
		rows = append(rows, row{Revision: s.Rev, Paths: s.Paths})
	}
	return json.Marshal(map[string]any{"changes": rows, "truncated": d.Truncated, "scanned": d.Scanned, "scoped": true})
}

// export copies one file the access reaches to the data directory of the
// add-on.
func (h *WorkspaceHost) export(ctx context.Context, c Call) (json.RawMessage, error) {
	var a struct {
		Path string `json:"path"`
		To   string `json:"to"`
	}
	if err := decodeArgs(c.Arguments, &a); err != nil {
		return nil, err
	}
	x, err := h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	var rc io.ReadCloser
	var size, version int64
	var abs string
	if h.Outputs != nil {
		var ok bool
		rc, size, ok, err = h.Outputs(ctx, x.Actor(), a.Path)
		if ok && err != nil {
			return nil, workspaceErr(err)
		}
		if !ok {
			rc = nil
		}
	}
	if rc != nil {
		defer func() { _ = rc.Close() }()
	} else {
		abs, _, err = target(x, a.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: path", ErrBadRequest)
		}
	}
	dstDir, dst, err := h.dataFile(c.AddonID, a.To, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dstDir.Close() }()
	if rc == nil {
		var node workspace.Node
		if rc, node, err = h.Store.Open(ctx, x.Actor(), abs); err != nil {
			return nil, workspaceErr(err)
		}
		defer func() { _ = rc.Close() }()
		if node.Kind != workspace.KindFile {
			return nil, fmt.Errorf("%w: not a file, or too large", ErrBadRequest)
		}
		size, version = node.Size, node.Version
	}
	if size > maxCopyBytes {
		return nil, fmt.Errorf("%w: not a file, or too large", ErrBadRequest)
	}
	f, err := dstDir.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscallNoFollow, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot write the file", ErrBadRequest)
	}
	_, cerr := io.Copy(f, io.LimitReader(rc, maxCopyBytes))
	if e := f.Close(); cerr == nil {
		cerr = e
	}
	if cerr != nil {
		return nil, cerr
	}
	return json.Marshal(map[string]int64{"version": version})
}

// errChatFilesImport is the refusal of an import that the apply of a chat's
// write tool makes in any other form than a new file in the chat's folder.
var errChatFilesImport = fmt.Errorf("%w: a write tool saves a new file into the chat folder only: set chatFolder, without overwrite or baseVersion", ErrBadRequest)

// importFile writes one file of the data directory of the add-on into a folder
// the access may write. With chatFolder, path is the name of a file in the
// chat's own folder. The apply of a chat's write tool that declares chatFiles
// (c.ChatFiles) may only do that, and never replaces a file: a name that is
// taken gives the new file another name (conflictOf).
func (h *WorkspaceHost) importFile(ctx context.Context, c Call) (json.RawMessage, error) {
	var a struct {
		From        string `json:"from"`
		Path        string `json:"path"`
		BaseVersion int64  `json:"baseVersion"`
		Overwrite   bool   `json:"overwrite"`
		ChatFolder  bool   `json:"chatFolder"`
	}
	if err := decodeArgs(c.Arguments, &a); err != nil {
		return nil, err
	}
	if c.ChatFiles && (!a.ChatFolder || a.Overwrite || a.BaseVersion != 0) {
		return nil, errChatFilesImport
	}
	if c.Scope != "act" && (!c.ChatFiles || c.ChatID == "") {
		// The broker lets no other request through; refuse it here too.
		return nil, errNoChat
	}
	x, err := h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	var abs string
	if a.ChatFolder {
		if abs, err = h.chatTarget(ctx, x, a.Path); err != nil {
			return nil, err
		}
	} else {
		var write bool
		abs, write, err = target(x, a.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: path", ErrBadRequest)
		}
		if !write {
			return nil, errReadOnly
		}
	}
	srcDir, src, err := h.dataFile(c.AddonID, a.From, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = srcDir.Close() }()
	f, err := srcDir.OpenFile(src, os.O_RDONLY|syscallNoFollow, 0)
	if err != nil {
		return nil, ErrNotFound
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxCopyBytes {
		return nil, fmt.Errorf("%w: not a file, or too large", ErrBadRequest)
	}
	node, err := h.Store.Put(ctx, x.Actor(), abs, f, workspace.PutOptions{BaseVersion: a.BaseVersion, Overwrite: a.Overwrite, MaxSize: maxCopyBytes, Title: "Write " + path.Base(abs)})
	if err != nil {
		return nil, workspaceErr(err)
	}
	out := map[string]any{"version": node.Version, "path": addonPath(x, node.Path)}
	if node.ConflictOf != "" {
		// Someone changed the file after the add-on read it, so the store kept
		// both. conflictOf is the path the add-on asked for.
		out["conflictOf"] = addonPath(x, node.ConflictOf)
	}
	if a.ChatFolder && h.ChatFilesChanged != nil {
		act := x.Actor()
		h.ChatFilesChanged(ctx, act.Principal, act.ChatID)
	}
	return json.Marshal(out)
}

// chatTarget is the workspace path of the file name in the folder of the
// access's chat. The name is one segment. The folder must be one the access
// itself reaches and may write, by the same mapping as any path of the
// add-on, so the fence of a scoped chat and a read-only place apply as they
// do for target. A call that no chat made has no chat folder.
func (h *WorkspaceHost) chatTarget(ctx context.Context, x session.Access, name string) (string, error) {
	act := x.Actor()
	if act.ChatID == "" || h.ChatFolder == nil {
		return "", errNoChat
	}
	// target trims a path as the file tools do; a name with outer spaces must
	// not read as a path that leaves the chat folder.
	name = strings.TrimSpace(name)
	bad := fmt.Errorf("%w: with chatFolder, path is a file name", ErrBadRequest)
	if name == "" || strings.ContainsAny(name, "/\\") || session.CheckGuestPath(name) != nil {
		return "", bad
	}
	segs, err := workspace.SplitPath("/" + name)
	if err != nil || len(segs) != 1 || segs[0] != name {
		return "", bad
	}
	dir, err := h.ChatFolder(ctx, act.Principal, act.ChatID)
	if err != nil || dir == "" {
		return "", errNoChat
	}
	abs := strings.TrimSuffix(dir, "/") + workspace.JoinPath(segs)
	rel := addonPath(x, abs)
	if rel == "" {
		return "", errNoChat
	}
	got, write, err := target(x, rel)
	switch {
	case err != nil || got != abs:
		return "", errNoChat
	case !write:
		return "", errReadOnly
	}
	return abs, nil
}
