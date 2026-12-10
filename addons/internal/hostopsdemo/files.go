// SPDX-License-Identifier: MIT
package hostopsdemo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"os"
	"path"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/hostclient"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// WithData sets the data directory of the add-on, where the files that it
// takes from chats live.
func (r *Runtime) WithData(dir string) *Runtime {
	r.data = dir
	return r
}

// userDir is the folder of one person's files, relative to the data
// directory. An add-on has no other way to keep one person's file from
// another, so each read looks only in the folder of its caller.
func userDir(e contract.Envelope) string {
	return path.Join("files", digest(e.Authority.Actor.UserID))
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// fileName keeps the characters that an output name may have.
func fileName(p string) string {
	name := strings.Map(func(c rune) rune {
		if c < 128 && (c == '.' || c == '-' || c == '_' || (c >= '0' && c <= '9') || (c|32 >= 'a' && c|32 <= 'z')) {
			return c
		}
		return '_'
	}, path.Base(p))
	if len(name) > 100 {
		name = name[len(name)-100:]
	}
	if strings.Trim(name, ".") == "" {
		return "file"
	}
	return name
}

// attach takes a file of the calling chat and sends it to the person. A
// refusal is a result, not an error, so that the model reads why.
func (r *Runtime) attach(ctx context.Context, e contract.Envelope, source string) (contract.Result, error) {
	// delegation.get says what the host can do, with no need to try.
	d, err := hostclient.Delegation(ctx, r.host, e.Request.OperationID)
	if err != nil {
		return contract.Result{}, err
	}
	if !d.SupportsChatExport() {
		return result(map[string]string{"refused": "This server cannot hand over files of a chat."})
	}
	name := fileName(source)
	to := path.Join(userDir(e), name)
	got, err := hostclient.ExportChatFile(ctx, r.host, e.Request.OperationID, contract.ChatExportRequest{Path: source, To: to})
	if he := (*contract.HostError)(nil); errors.As(err, &he) {
		return result(map[string]string{"refused": he.Message})
	} else if err != nil {
		return contract.Result{}, err
	}
	out := map[string]any{"name": name, "size": got.Size, "sent": false}
	if d.Delegation == "" {
		return result(out)
	}
	req := contract.NotifyRequest{Delegation: d.Delegation, Text: "Here is " + name + "."}
	if d.SupportsMessageFiles() {
		// An older host refuses the whole request when it has Files; the
		// text then only names the file.
		req.Files = []contract.MessageFile{{From: to, Name: name}}
	}
	// The ID of the call, as for the export: the host then holds the message
	// to the call's privacy level, which a background ID does not carry.
	sent, err := hostclient.Notify(ctx, r.host, e.Request.OperationID, req)
	if err != nil {
		r.refused(contract.ConnectorNotifyOp, err)
		return result(out)
	}
	out["sent"], out["files"] = true, sent.Files
	return result(out)
}

// openFile opens one file of the calling person. The root keeps a name from
// leaving that person's folder.
func (r *Runtime) openFile(e contract.Envelope) (*os.File, contract.OutputDescription, error) {
	none := contract.OutputDescription{}
	var args struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(e.Request.Arguments, &args) != nil || args.Name != fileName(args.Name) {
		return nil, none, protocol.ErrBadRequest
	}
	root, err := os.OpenRoot(r.data)
	if err != nil {
		return nil, none, protocol.ErrNotFound
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(path.Join(userDir(e), args.Name))
	if err != nil {
		return nil, none, protocol.ErrNotFound
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, none, protocol.ErrNotFound
	}
	mediaType, _, err := mime.ParseMediaType(mime.TypeByExtension(path.Ext(args.Name)))
	if err != nil {
		mediaType = "application/octet-stream"
	}
	return f, contract.OutputDescription{Handle: "f" + digest(args.Name), Name: args.Name, MediaType: mediaType, Size: info.Size()}, nil
}

// file is the read that shows one file: its single output is the file.
func (r *Runtime) file(e contract.Envelope) (contract.Result, error) {
	f, out, err := r.openFile(e)
	if err != nil {
		return contract.Result{}, err
	}
	_ = f.Close()
	res, err := result(map[string]string{"name": out.Name})
	res.Outputs = []contract.OutputDescription{out}
	return res, err
}

// OpenOutput serves the bytes of the output of the read "file". It gets the
// same request as the read, and checks again whose file it is.
func (r *Runtime) OpenOutput(_ context.Context, e contract.Envelope, handle string) (io.ReadCloser, error) {
	f, out, err := r.openFile(e)
	if err != nil {
		return nil, err
	}
	if out.Handle != handle {
		_ = f.Close()
		return nil, protocol.ErrNotFound
	}
	return f, nil
}
