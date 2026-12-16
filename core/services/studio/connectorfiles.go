package studio

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// maxFilesPerTurn is how many files of one turn go to a sender; the others
// stay in the chat.
const maxFilesPerTurn = 5

// outboundTypes are the files that go to a sender, by extension, with the
// type the platform gets. Documents, data, pictures, sound, video and
// archives go; programs, scripts and pages that a client could run do not.
var outboundTypes = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".log": "text/plain",
	".csv": "text/csv", ".tsv": "text/tab-separated-values",
	".json": "application/json", ".yaml": "application/yaml", ".yml": "application/yaml", ".xml": "application/xml",
	".pdf":  "application/pdf",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".odt":  "application/vnd.oasis.opendocument.text", ".ods": "application/vnd.oasis.opendocument.spreadsheet",
	".odp": "application/vnd.oasis.opendocument.presentation",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4",
	".mp4": "video/mp4", ".webm": "video/webm",
	".zip": "application/zip",
}

// outboundType is the type a file goes with, and false for a file that does
// not go.
func outboundType(name string) (string, bool) {
	t, ok := outboundTypes[strings.ToLower(path.Ext(name))]
	return t, ok
}

var errFileTooLarge = errors.New("the file is too large")

// turnFiles are the files that a turn of a chat made or changed, among those
// the chat's access reaches. A file that a connector tool returned is not one
// of them: the model did not choose to send it (see attach_file). turn is the number of the turn; 0 means it is
// not known, and the files changed since the turn began are taken instead.
func (c *Connectors) turnFiles(ctx context.Context, b connectors.Binding, x session.Access, chatID string, turn int, since time.Time) []session.ChatFile {
	if !c.svc.d.Files.Available() {
		return nil
	}
	cf, err := c.svc.mgr.FilesIn(ctx, principal(b.Owner), chatID, x.Place())
	if err != nil {
		c.log.Warn("studio: could not list the files of a connector turn", "binding", b.ID, "error", err)
		return nil
	}
	var out []session.ChatFile
	for _, f := range cf.Files {
		if f.Origin == session.FileFromUser || f.Received {
			continue
		}
		if (turn > 0 && f.Turn == turn) || (turn == 0 && !f.At.Before(since)) {
			out = append(out, f)
		}
	}
	return out
}

// outFile is a file on its way to a sender. made says that the turn made or
// changed it, so the sender may be told "I made"; else the agent attached it.
type outFile struct {
	path, name string
	made       bool
}

// outgoing lists what goes with the answer: the files the turn made or
// changed, then the files the agent attached, each path once.
func (c *Connectors) outgoing(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, x session.Access, chatID string, turn int, since time.Time) []outFile {
	var out []outFile
	// The files of a handover worker go with the notice of its job, once.
	jobSends := c.svc.workerFiles(ctx, x, principal(b.Owner), chatID)
	seen := map[string]bool{}
	for _, f := range c.turnFiles(ctx, b, x, chatID, turn, since) {
		// The time of the write, not of this reply: the reply can run long
		// after the turn and the job ended.
		if !seen[f.Path] && !jobSends(f.Path, f.At) {
			seen[f.Path] = true
			out = append(out, outFile{path: f.Path, name: contract.SafeFileName(f.Name), made: true})
		}
	}
	for _, p := range c.takeAttached(x.Actor().Principal, chatID, m.Chat, m.Thread) {
		if !seen[p] && !jobSends(p, since) {
			seen[p] = true
			out = append(out, outFile{path: p, name: contract.SafeFileName(path.Base(p))})
		}
	}
	return out
}

// sendFiles hands the files of a turn to the sender after the answer: those
// the turn made and those the agent attached. A file that cannot go is named
// in one plain message, with the reason. When the answer presents a file and
// none went, the message says so.
func (c *Connectors) sendFiles(b connectors.Binding, token string, m contract.ConnectorMessage, chatID string, turn int, since time.Time, answer string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Read again: the reply holds the binding of when it began, and files may
	// have been turned off since.
	b, err := c.o.Store.GetBinding(ctx, b.ID)
	if err != nil {
		c.log.Warn("studio: the files of a connector turn are not sent", "chat", chatID, "error", err)
		return
	}
	if !b.SendsFiles() {
		return
	}
	limits := c.FileLimits(ctx, b)
	if limits.Send.Bytes <= 0 {
		return // the kind declares no way to send files
	}
	// The files go with the chat's access, resolved now: a scoped agent's
	// reply sends nothing from outside its folders, whatever was marked.
	x, err := c.svc.ChatAccess(ctx, b.Owner, chatID)
	if err != nil {
		c.log.Warn("studio: the files of a connector turn are not sent", "binding", b.ID, "error", err)
		return
	}
	files := c.outgoing(ctx, b, m, x, chatID, turn, since)
	v := c.voice(ctx, b, m.SenderID, m.Chat)
	notes, sent := c.sendList(ctx, v, b, token, m, x, files)
	if sent == 0 && len(notes) == 0 && promisesFile(answer) {
		// The answer showed a file and none went: the sender must not wait
		// for it. The answer itself is not changed.
		notes = append(notes, v.T("file.promise"))
	}
	if len(notes) > 0 {
		c.say(b, token, m.Chat, m.Thread, strings.Join(notes, "\n"))
	}
}

// sendList sends files to a sender with the access x, at most maxFilesPerTurn
// of them. A file that cannot go is named in a sentence of the returned notes;
// sent is how many bytes went. The caller says the notes, once.
func (c *Connectors) sendList(ctx context.Context, v hostmsg.Voice, b connectors.Binding, token string, m contract.ConnectorMessage, x session.Access, files []outFile) (notes []string, sent int64) {
	limits := c.FileLimits(ctx, b)
	for i, f := range files {
		if i == maxFilesPerTurn {
			notes = append(notes, v.T("file.more", "n", len(files)-i))
			break
		}
		mimeType, ok := outboundType(f.name)
		if !ok {
			if f.made {
				notes = append(notes, v.T("file.made_not_sent", "name", f.name))
			} else {
				notes = append(notes, v.T("file.type_not_sent", "name", f.name))
			}
			continue
		}
		if note := c.sendHandled(ctx, v, b, token, m, x, f, mimeType, limits, &sent); note != "" {
			notes = append(notes, note)
		}
	}
	return notes, sent
}

// maxReasonRunes bounds the platform's reason in a message to the sender.
const maxReasonRunes = 160

// sendReason is ": <why>" when the add-on says why the platform refused a
// file (a missing permission, say), cut to one short line, and "" otherwise.
func sendReason(err error) string {
	var ce *contract.ConnectorError
	if !errors.As(err, &ce) {
		return ""
	}
	why := strings.Join(strings.Fields(ce.Message), " ")
	if r := []rune(why); len(r) > maxReasonRunes {
		why = string(r[:maxReasonRunes]) + "…"
	}
	if why == "" {
		return ""
	}
	return ": " + why
}
