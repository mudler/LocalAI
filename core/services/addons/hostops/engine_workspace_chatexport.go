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

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// badRequest is a refusal whose message the add-on gets as it is written.
type badRequest string

func (e badRequest) Error() string { return string(e) }
func (badRequest) Unwrap() error   { return ErrBadRequest }

// errOutsideChat is the refusal of every path that is not a file of the calling
// chat. It is the same for all of them, so it says nothing about what exists
// elsewhere.
const errOutsideChat = badRequest("path is outside the folder of this chat; copy the file there first")

// exportChat copies one file of the calling chat to the data directory of the
// add-on: a file in the chat's folder, or one a tool published to the chat.
// Unlike export it never reaches the rest of what the chat's access reaches.
func (h *WorkspaceHost) exportChat(ctx context.Context, c Call) (json.RawMessage, error) {
	var a contract.ChatExportRequest
	if err := decodeArgs(c.Arguments, &a); err != nil {
		return nil, err
	}
	// The copy is kept by the add-on, which a zero-retention call forbids.
	if !privacy.AllowsLevel(c.Privacy, privacy.StoreContent) {
		return nil, errNoChat
	}
	// Only the host's binding names the calling chat. access would take the
	// chat of an unbound act request from its resource.
	if c.ChatID == "" {
		return nil, errNoChat
	}
	x, err := h.access(ctx, c)
	if err != nil {
		return nil, err
	}
	act := x.Actor()
	if act.ChatID == "" || h.ChatFolder == nil {
		return nil, errNoChat
	}
	// Asked for published files too: it is what refuses an incognito chat.
	dir, err := h.ChatFolder(ctx, act.Principal, act.ChatID)
	// An empty folder would make every path a path inside it.
	if dir = strings.TrimSuffix(dir, "/"); err != nil || dir == "" {
		return nil, errNoChat
	}
	var rc io.ReadCloser
	var res contract.ChatExportResult
	if strings.HasPrefix(a.Path, files.OutputPrefix) {
		rc, res, err = h.openChatOutput(ctx, act, a.Path)
	} else {
		rc, res, err = h.openChatFile(ctx, x, dir, a.Path)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	dstDir, dst, err := h.dataFile(c.AddonID, a.To, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dstDir.Close() }()
	f, err := dstDir.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscallNoFollow, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot write the file", ErrBadRequest)
	}
	// CopyN fails on a source that ends early, so a cut file never passes.
	_, cerr := io.CopyN(f, rc, res.Size)
	if e := f.Close(); cerr == nil {
		cerr = e
	}
	if cerr != nil {
		_ = dstDir.Remove(dst)
		return nil, cerr
	}
	return json.Marshal(res)
}

var errNotAFile = fmt.Errorf("%w: not a file, or too large", ErrBadRequest)

// openChatOutput opens a file a tool published to the chat of act. Outputs
// opens the files of that chat only, so one of another chat is not found there.
func (h *WorkspaceHost) openChatOutput(ctx context.Context, act workspace.Actor, guest string) (io.ReadCloser, contract.ChatExportResult, error) {
	none := contract.ChatExportResult{}
	if h.Outputs == nil {
		return nil, none, errOutsideChat
	}
	rc, size, ok, err := h.Outputs(ctx, act, guest)
	switch {
	case !ok, errors.Is(err, workspace.ErrNotFound), errors.Is(err, session.ErrNotFound):
		return nil, none, errOutsideChat
	case err != nil:
		return nil, none, workspaceErr(err)
	case size > maxCopyBytes:
		_ = rc.Close()
		return nil, none, errNotAFile
	}
	return rc, contract.ChatExportResult{Name: path.Base(guest), Size: size}, nil
}

// openChatFile opens a file of the chat folder dir. It maps the path as the
// chat's file tools do (target does not know /workspace/home/... in a chat
// without an agent folder), then keeps it to dir. The workspace store holds
// files and folders only, so no link can lead out of dir.
func (h *WorkspaceHost) openChatFile(ctx context.Context, x session.Access, dir, guest string) (io.ReadCloser, contract.ChatExportResult, error) {
	none := contract.ChatExportResult{}
	t, err := x.Place().Resolve(guest)
	if err != nil || !strings.HasPrefix(t.Abs, dir+"/") {
		return nil, none, errOutsideChat
	}
	rc, node, err := h.Store.Open(ctx, x.Actor(), t.Abs)
	if err != nil {
		return nil, none, workspaceErr(err)
	}
	// Check what was opened, not only what was asked.
	switch {
	case !strings.HasPrefix(node.Path, dir+"/"):
		err = errOutsideChat
	case node.Kind != workspace.KindFile || node.Size > maxCopyBytes:
		err = errNotAFile
	}
	if err != nil {
		_ = rc.Close()
		return nil, none, err
	}
	return rc, contract.ChatExportResult{Name: node.Name, Size: node.Size, Version: node.Version}, nil
}
