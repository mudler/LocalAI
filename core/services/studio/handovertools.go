package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// handoverFilesTimeout is how long the send of the files of one job may take.
var handoverFilesTimeout = func() *atomic.Int64 {
	v := new(atomic.Int64)
	v.Store(int64(2 * time.Minute))
	return v
}()

// noticeFiles is the kind of the notice that sends the files of a job. It
// follows the notice of the result.
const noticeFiles = "files"

const handoverAttachDescription = "Give the person a file that already exists in your files: it is sent to them with the result of your work. " +
	"Files you write, edit or move with the file tools are attached without this call; use it for a file that a command made, or for a file of a folder you were given. " +
	"path is the exact path that your file tools or bash showed, such as /workspace/home/Docs/plan.pdf. " +
	"Only this call and the file tools send a file: never write a file name or a paperclip line as if it were sent. " +
	"A file that cannot be attached comes back with the reason: say it plainly in your result."

var (
	errHandoverFilesFull = fmt.Errorf("at most %d files go with the result of a job, and %d are marked already; say in your result which one is left out", maxFilesPerTurn, maxFilesPerTurn)
	errHandoverOver      = errors.New("the job is over, so no more files can be added to it")
)

// recordFile adds a path to the files of a job. Nothing is read or sent here:
// the host checks every path against the access of the parent chat when the
// result goes out. A path that the list holds already is not added twice.
func (h *Handovers) recordFile(ctx context.Context, x session.Access, id, p string) (added bool, err error) {
	same := func(a, b string) bool {
		if a == b {
			return true
		}
		ta, errA := x.Place().Resolve(a)
		tb, errB := x.Place().Resolve(b)
		return errA == nil && errB == nil && ta.Abs == tb.Abs
	}
	_, err = h.o.Store.Update(ctx, id, func(w *handover.Job) error {
		switch {
		case w.State.Final():
			return errHandoverOver
		case slices.ContainsFunc(w.Files, func(f string) bool { return same(f, p) }):
			return nil
		case len(w.Files) >= maxFilesPerTurn:
			return errHandoverFilesFull
		}
		w.Files = append(w.Files, p)
		w.Updated = h.o.Clock().UTC()
		added = true
		return nil
	})
	return added, err
}

// forgetFile takes a path back off the list of a job, when the tool that was
// to write it failed.
func (h *Handovers) forgetFile(ctx context.Context, x session.Access, id, p string) {
	_, err := h.o.Store.Update(ctx, id, func(w *handover.Job) error {
		w.Files = slices.DeleteFunc(w.Files, func(f string) bool { return f == p })
		return nil
	})
	if err != nil && !errors.Is(err, handover.ErrNotFound) {
		h.log.Warn("studio: could not take back a file of a handover job", "job", id, "error", err)
	}
}

// workerFiles are the paths in the store that the jobs of a chat send with
// their result, for the jobs that were at work since the time given. A worker
// writes into the files of its parent chat, so a turn of that chat that ends
// meanwhile sees the files as its own. The job has the only notice that sends
// them, and the reply of the turn must not send them too.
func (s *Service) workerFiles(ctx context.Context, x session.Access, p, chatID string, since time.Time) map[string]bool {
	h := s.handovers
	if h == nil {
		return nil
	}
	jobs, err := h.o.Store.ListParent(ctx, p, chatID)
	if err != nil {
		h.log.Warn("studio: could not read the handover jobs of a chat", "chat", chatID, "error", err)
		return nil
	}
	out := map[string]bool{}
	for _, j := range jobs {
		if j.State.Final() && j.Ended.Before(since) {
			continue
		}
		for _, f := range j.Files {
			if t, err := x.Place().Resolve(f); err == nil {
				out[t.Abs] = true
			}
		}
	}
	return out
}

// workerFileTools gives the worker of a job what it needs to send files with
// its result. The worker works in the files of its parent chat, so a change it
// makes is recorded there as the parent's, and the job keeps a list of its own:
// write_file, edit_file (path) and move_file (to) add the file they changed,
// and attach_file adds a file that a command made. x is the access of the
// parent chat. The list holds paths only; the host checks each one against the
// access of the parent chat when it sends, so nothing here makes a file go
// that the chat could not send.
func (h *Handovers) workerFileTools(x session.Access, j handover.Job, tools []session.Tool) []session.Tool {
	out := slices.Clone(tools)
	for i, tool := range out {
		field := map[string]string{"write_file": "path", "edit_file": "path", "move_file": "to"}[tool.Name]
		if field == "" {
			continue
		}
		run := tool.Run
		out[i].Run = func(ctx context.Context, args json.RawMessage) (string, error) {
			// The file is on the list before the tool writes it: the reply of
			// a turn of the parent chat that ends meanwhile must see that the
			// job sends this file (see workerFiles).
			var in map[string]any
			_ = json.Unmarshal(args, &in)
			p, _ := in[field].(string)
			p = strings.TrimSpace(p)
			added := false
			if p != "" {
				if _, rerr := x.Place().Resolve(p); rerr == nil {
					// A file beyond the limit stays in the files of the chat;
					// the worker is not told, since it did nothing wrong.
					var err error
					if added, err = h.recordFile(ctx, x, j.ID, p); err != nil && !errors.Is(err, errHandoverFilesFull) && !errors.Is(err, errHandoverOver) {
						h.log.Warn("studio: could not note a file of a handover job", "job", j.ID, "error", err)
					}
				}
			}
			res, err := run(ctx, args)
			if err != nil && added {
				h.forgetFile(context.WithoutCancel(ctx), x, j.ID, p)
			}
			return res, err
		}
	}
	if !hasTool(out, attachFileName) {
		out = append(out, session.Tool{
			Name: attachFileName, Description: handoverAttachDescription, Schema: json.RawMessage(attachFileSchema),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				return h.attachWorkerFile(ctx, x, j, raw)
			},
		})
	}
	return out
}

// attachWorkerFile is attach_file of a worker: it checks the file now, so the
// worker learns at once why a file cannot go, and keeps the path on the job.
func (h *Handovers) attachWorkerFile(ctx context.Context, x session.Access, j handover.Job, raw json.RawMessage) (string, error) {
	c := h.svc.connectors
	if c == nil {
		return "", errors.New("files cannot be sent from here")
	}
	in, err := session.DecodeArgs[struct{ Path string }](raw)
	if err != nil {
		return "", err
	}
	b, why, err := h.bindingOf(ctx, j)
	if err != nil {
		return "", err
	}
	if why != "" || !b.SendsFiles() {
		return "", errors.New("files cannot be sent with this result")
	}
	_, name, err := c.checkAttach(ctx, x, b, in.Path)
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(in.Path)
	switch added, err := h.recordFile(ctx, x, j.ID, p); {
	case errors.Is(err, errHandoverFilesFull), errors.Is(err, errHandoverOver):
		return "", err
	case err != nil:
		return "", fmt.Errorf("the file could not be marked: %w", err)
	case !added:
		return name + " is attached already.", nil
	}
	return name + " is attached: it is sent to the person with your result. Do not give them a path.", nil
}

// handoverFileTools gives the worker chat rec of a job its file tools, when the
// binding of the job sends files. Any other chat is left as it is.
func (s *Service) handoverFileTools(ctx context.Context, x session.Access, rec session.ChatRecord, tools []session.Tool) []session.Tool {
	h := s.handovers
	if h == nil || s.connectors == nil || rec.AgentID == "" || rec.Origin != session.OriginConnector || !s.d.Files.Available() {
		return tools
	}
	j, err := h.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	if err != nil {
		if !errors.Is(err, handover.ErrNotFound) {
			h.log.Warn("studio: could not read the handover job of a chat", "chat", rec.ID, "error", err)
		}
		return tools
	}
	if j.State.Final() {
		return tools
	}
	if b, why, err := h.bindingOf(ctx, j); err != nil || why != "" || !b.SendsFiles() {
		return tools
	}
	return h.workerFileTools(x, j, tools)
}

// sendJobFiles sends the files of a job to its conversation, with the access of
// the parent chat as it is now. Every path is checked again: the file or the
// access can have changed since the worker marked it. A file that cannot go is
// named in one plain message; one that is gone or out of reach is not.
// It reports whether the notice is done; false leaves the claim for the caller.
func (h *Handovers) sendJobFiles(ctx context.Context, j handover.Job) (done bool, err error) {
	c := h.svc.connectors
	b, why, err := h.bindingOf(ctx, j)
	switch {
	case err != nil:
		return false, err
	case why != "" || !b.SendsFiles():
		return true, nil
	}
	x, err := h.svc.ChatAccess(ctx, j.Owner, j.ParentChat)
	if err != nil {
		if ctx.Err() != nil {
			return false, nil
		}
		// A chat that is gone or a folder that is missing will not come back
		// by itself: the files stay in the files of the person. The error is
		// not logged: it can hold a path.
		h.log.Warn("studio: the files of a handover job are not sent: no access to the parent chat", "job", j.ID)
		return true, nil
	}
	token, err := c.openToken(ctx, b)
	if err != nil {
		return false, err
	}
	v := c.voiceOf(ctx, j.Route.Binding, j.Sender.ID, j.Route.Chat)
	limits := c.FileLimits(ctx, b)
	var (
		files []outFile
		notes []string
		seen  = map[string]bool{}
	)
	for _, p := range j.Files {
		abs, name, err := c.checkAttach(ctx, x, b, p)
		var refusal *attachRefusal
		switch {
		case errors.As(err, &refusal) && refusal.kind == refuseType:
			notes = append(notes, v.T("file.type_not_sent", "name", refusal.name))
		case errors.As(err, &refusal) && refusal.kind == refuseTooBig:
			notes = append(notes, noteSendTooBig(v, refusal.name, limits))
		case err != nil:
			// Gone, outside the access, a folder or empty: nothing to name.
		case !seen[abs]:
			seen[abs] = true
			files = append(files, outFile{path: abs, name: name})
		}
	}
	if len(j.Files) > 0 && len(files) == 0 && len(notes) == 0 {
		h.log.Info("studio: every file of a handover job was refused", "job", j.ID, "files", len(j.Files))
	}
	m := contract.ConnectorMessage{Chat: j.Route.Chat, Thread: j.Route.Thread, SenderID: j.Sender.ID}
	// The send has its own limit. A stop of the server is told apart from it
	// by the parent context: only a stop leaves the notice for a retry. A send
	// that ran out of time may have sent some files, and sending them all again
	// on every pass would never end, so the notice is done and the person is
	// told which files may not have arrived.
	sendCtx, cancel := context.WithTimeout(ctx, time.Duration(handoverFilesTimeout.Load()))
	defer cancel()
	more, _ := c.sendList(sendCtx, v, b, token, m, x, files)
	notes = append(notes, more...)
	if ctx.Err() != nil {
		return false, nil
	}
	if sendCtx.Err() != nil && len(files) > 0 {
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = f.name
		}
		notes = append(notes, v.T("handover.files_unsure", "code", j.Code, "names", strings.Join(names, ", ")))
	}
	if len(notes) > 0 {
		c.say(b, token, j.Route.Chat, j.Route.Thread, strings.Join(notes, "\n"))
	}
	return true, nil
}
