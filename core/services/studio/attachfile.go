package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const attachFileName = "attach_file"

const attachFileDescription = "Give the person a file that already exists in your files: it is sent to them with your answer. " +
	"Files you make or change in a turn are attached without this call; use it for a file from an earlier turn, from a folder you were given, or one that a tool returned. " +
	"path is the exact path that your file tools or bash showed, such as /workspace/home/Docs/plan.pdf. " +
	"Only this call sends a file: never write a file name or a paperclip line as if it were sent. " +
	"A file that cannot be attached comes back with the reason: tell the person plainly."

const attachFileSchema = `{"type":"object","properties":{"path":{"type":"string","description":"The path of the file, such as /workspace/chat/report.docx."}},"required":["path"]}`

// attachTools returns attach_file for a chat that a connector started whose
// binding sends files. Any other chat has no such tool: a person in Studio
// sees the files of the chat there. The tool only marks the file; sendFiles
// reads and sends it after the answer, through the send_file op that any
// connector add-on serves. The mark is in the memory of this process, so a
// process that writes no answers (ConnectorOptions.TurnsOnly) has no such tool.
func (s *Service) attachTools(ctx context.Context, x session.Access, rec session.ChatRecord) []session.Tool {
	c := s.connectors
	if c == nil || c.o.TurnsOnly || rec.Origin != session.OriginConnector || rec.Kind == session.KindSubAgent || !s.d.Files.Available() {
		return nil
	}
	b, err := c.o.Store.GetBinding(ctx, rec.OriginID)
	if err != nil || !b.SendsFiles() {
		return nil
	}
	return []session.Tool{{
		Name: attachFileName, Description: attachFileDescription, Schema: json.RawMessage(attachFileSchema),
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			return c.attachFile(ctx, x, b, raw)
		},
	}}
}

// attachRefusal says why a file cannot go to a sender. It reads as the
// sentence for the model; the kind lets the host tell a person only what a
// person needs to know.
type attachRefusal struct {
	kind attachKind
	err  error
	name string
	size int64
}

type attachKind int

const (
	refuseGone   attachKind = iota // not found, or outside the access
	refuseType                     // a type that is not sent
	refuseTooBig                   // over the limit of the platform
	refuseOther                    // a folder, an empty file, or a platform without files
)

func (r *attachRefusal) Error() string { return r.err.Error() }
func (r *attachRefusal) Unwrap() error { return r.err }

// checkAttach checks one file against the access of a chat and the limits of a
// sender: the path must resolve inside the access, name a file, and the file
// must be one the binding can send. It returns the path in the store and the
// name the sender sees. Whoever sends a file calls it with the access that the
// send holds, so the check is the same for a file the model marks and a file
// that waits in a job.
func (c *Connectors) checkAttach(ctx context.Context, x session.Access, b connectors.Binding, p string) (abs, name string, err error) {
	t, err := x.Place().Resolve(p)
	if err != nil {
		return "", "", &attachRefusal{kind: refuseGone, err: notFound(err, p)}
	}
	n, err := c.svc.d.Files.Store().Stat(ctx, x.Actor(), t.Abs)
	if err != nil {
		return "", "", &attachRefusal{kind: refuseGone, err: notFound(err, p)}
	}
	name = contract.SafeFileName(n.Name)
	limits := c.FileLimits(ctx, b)
	switch {
	case n.Kind == workspace.KindDir:
		return "", name, &attachRefusal{kind: refuseOther, name: name, err: fmt.Errorf("%s is a folder, not a file; attach the files in it one by one", p)}
	case !outboundAllowed(name):
		return "", name, &attachRefusal{kind: refuseType, name: name, err: fmt.Errorf("%s is not sent: files of this type (%s) are not sent here. Documents, data, pictures, sound, video and zip files are", name, path.Ext(name))}
	case n.Size == 0:
		return "", name, &attachRefusal{kind: refuseOther, name: name, err: fmt.Errorf("%s is empty, so there is nothing to send", name)}
	case limits.Send.Bytes <= 0:
		return "", name, &attachRefusal{kind: refuseOther, name: name, err: fmt.Errorf("files cannot be sent on this platform: paste short content in the answer instead")}
	case n.Size > limits.Send.Bytes:
		return "", name, &attachRefusal{kind: refuseTooBig, name: name, size: n.Size, err: refuseAttachTooBig(name, n.Size, limits)}
	}
	return t.Abs, name, nil
}

// attachFile checks the file against the chat's access and the limits of a
// sender, and marks it for the answer. The check is repeated when the file is
// sent, because the file or the access can change in between; this one lets
// the model tell the person at once why a file cannot go.
func (c *Connectors) attachFile(ctx context.Context, x session.Access, b connectors.Binding, raw json.RawMessage) (string, error) {
	if c.svc.turnTo(x.Actor().Principal, x.Actor().ChatID).IsWebOnly() {
		// A mark would wait and go out with the answer to a sender.
		return "", errors.New("this turn answers on the web page only, so no file goes to the messaging app; the person sees the files of this chat there")
	}
	in, err := session.DecodeArgs[struct{ Path string }](raw)
	if err != nil {
		return "", err
	}
	abs, name, err := c.checkAttach(ctx, x, b, in.Path)
	if err != nil {
		return "", err
	}
	// The place of the running turn: the answer of another destination must not
	// take this file.
	chat, thread, _ := c.PlaceOf(ctx, b.ID, x.Actor().ChatID)
	mark := attachMark{path: abs, chat: chat, thread: thread}
	key := key(x.Actor().Principal, x.Actor().ChatID)
	c.amu.Lock()
	defer c.amu.Unlock()
	marked := c.attached[key]
	if slices.Contains(marked, mark) {
		return name + " is attached already.", nil
	}
	here := 0
	for _, other := range marked {
		if other.chat == mark.chat && other.thread == mark.thread {
			here++
		}
	}
	if here >= maxFilesPerTurn {
		return "", fmt.Errorf("at most %d files go with one answer, and %d are marked already; tell the person which one is left out", maxFilesPerTurn, here)
	}
	if c.attached == nil {
		c.attached = map[string][]attachMark{}
	}
	c.attached[key] = append(marked, mark)
	return name + " is attached: it is sent to the person after your answer. Do not give them a path.", nil
}

// attachMark is a file that attach_file marked, and where the turn that marked
// it answers.
type attachMark struct{ path, chat, thread string }

// takeAttached returns the files that the turns of a chat marked for the place
// chat and thread, in the order of the calls, and forgets them.
func (c *Connectors) takeAttached(principal, chatID, chat, thread string) []string {
	c.amu.Lock()
	defer c.amu.Unlock()
	k := key(principal, chatID)
	var out []string
	var rest []attachMark
	for _, m := range c.attached[k] {
		if m.chat == "" || (m.chat == chat && m.thread == thread) {
			out = append(out, m.path)
		} else {
			rest = append(rest, m)
		}
	}
	if len(rest) == 0 {
		delete(c.attached, k)
	} else {
		c.attached[k] = rest
	}
	return out
}

// outboundAllowed says whether a file of this name goes to a sender.
func outboundAllowed(name string) bool {
	_, ok := outboundType(name)
	return ok
}

// notFound tells the model that a path is not a file it can reach. A path
// outside the chat's access and a path that does not exist look the same.
func notFound(err error, p string) error {
	if errors.Is(err, workspace.ErrNotFound) || errors.Is(err, workspace.ErrReadOnly) {
		return fmt.Errorf("%s was not found", p)
	}
	return fmt.Errorf("%s cannot be attached: %w", p, err)
}
