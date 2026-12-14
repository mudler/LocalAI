// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// The files of connector.notify and conversation.post leave the system, so
// they come from one place only: regular files in the data directory of the
// add-on that calls. Every file of a request is opened and checked before any
// is copied or the message goes.

// messageTimeout bounds a message with files: copying ten large files takes
// longer than the default of an operation.
const messageTimeout = 2 * time.Minute

// ErrNoFileStore is what DelegatedHost.Stage returns when the server keeps no
// files.
var ErrNoFileStore = errors.New("no file storage")

// messageFiles are the files of one request.
type messageFiles struct {
	open []*os.File
	// results is one per file, in the order of the request. A file is named
	// until a sender says that it takes it.
	results []contract.MessageFileResult
	// copies are the staged copies, one set for each send, so that a send
	// that ends can delete its own. Nil when none is made.
	copies [][]connectors.OutboundFile
	// made are the keys of every copy, and taken those that are no longer the
	// host's to delete.
	made    []string
	taken   map[string]bool
	discard func()
	// answered says that a connection told what it did with the files.
	answered bool
}

// openMessageFiles opens every file of a request, or refuses the request.
func (h *DelegatedHost) openMessageFiles(addonID string, in []contract.MessageFile) (*messageFiles, error) {
	m := &messageFiles{}
	for i, f := range in {
		file, err := h.openMessageFile(addonID, f.From)
		if err != nil {
			m.close()
			return nil, fmt.Errorf("%w (files[%d])", err, i)
		}
		m.open = append(m.open, file)
		name := f.Name
		if name == "" {
			name = path.Base(f.From)
		}
		m.results = append(m.results, contract.MessageFileResult{Name: cleanFileName(name),
			State: contract.MessageFileNamed, Reason: contract.FileReasonUnavailable})
	}
	return m, nil
}

var errMessageFile = fmt.Errorf("%w: each file must be a regular file of at most %d bytes inside the add-on data directory", ErrBadRequest, contract.MaxMessageFileBytes)

func (h *DelegatedHost) openMessageFile(addonID, from string) (*os.File, error) {
	if h.DataDir == nil {
		return nil, errMessageFile
	}
	dir, name, err := dataFileIn(h.DataDir, addonID, from, false)
	if err != nil {
		return nil, errMessageFile
	}
	defer func() { _ = dir.Close() }()
	// os.Root follows a link that stays inside the folder, whatever the flags
	// of the open say. So the name must be a regular file now, and the open
	// file must be that one: not a link that took its place meanwhile.
	checked, err := dir.Lstat(name)
	if err != nil || !checked.Mode().IsRegular() {
		return nil, errMessageFile
	}
	if h.opening != nil {
		h.opening()
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscallNoFollow|syscallNonBlock, 0)
	if err != nil {
		return nil, errMessageFile
	}
	if fi, err := f.Stat(); err != nil || !os.SameFile(checked, fi) || fi.Size() > contract.MaxMessageFileBytes {
		_ = f.Close()
		return nil, errMessageFile
	}
	return f, nil
}

// cleanFileName is the name a file goes under. A format character can make a
// name read as another type, so none stays.
func cleanFileName(name string) string {
	return contract.SafeFileName(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(name, "_")))
}

// none marks every file as not sent, for one reason.
func (m *messageFiles) none(reason string) {
	for i := range m.results {
		m.results[i].Reason = reason
	}
}

// stage copies every file once for each of sends. A conversation that keeps
// nothing, or a server with no file storage, makes no copy and sends none.
func (m *messageFiles) stage(ctx context.Context, h *DelegatedHost, c Call, sends int) error {
	if len(m.open) == 0 {
		return nil
	}
	if !privacy.AllowsLevel(c.Privacy, privacy.StoreContent) {
		m.none(contract.FileReasonPrivate)
		return nil
	}
	if h.Stage == nil || h.Discard == nil {
		return nil
	}
	m.taken = map[string]bool{}
	m.discard = func() { m.discardUntaken(context.WithoutCancel(ctx), h) }
	copies := make([][]connectors.OutboundFile, sends)
	for n := range copies {
		for i, f := range m.open {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("copy a file of a message: %w", err)
			}
			// The limit again: the add-on may write on while the host reads.
			key, size, err := h.Stage(ctx, f, contract.MaxMessageFileBytes)
			switch {
			case errors.Is(err, ErrNoFileStore):
				return nil
			case errors.Is(err, workspace.ErrTooLarge):
				return fmt.Errorf("%w (files[%d])", errMessageFile, i)
			case err != nil:
				return fmt.Errorf("copy a file of a message: %w", err)
			}
			m.made = append(m.made, key)
			name := m.results[i].Name
			copies[n] = append(copies[n], connectors.OutboundFile{Name: name, MIME: session.MimeOf(name), Key: key, Size: size})
		}
	}
	m.copies = copies
	return nil
}

// forSend is the copies of send n, nil when none is made.
func (m *messageFiles) forSend(n int) []connectors.OutboundFile {
	if m.copies == nil {
		return nil
	}
	return m.copies[n]
}

// failed records that send n gave an error. Its copies stay when the message
// may have been taken all the same: the sweep removes them later.
func (m *messageFiles) failed(n int, err error) {
	if !errors.Is(err, ErrOutcomeUnknown) {
		return
	}
	for _, f := range m.forSend(n) {
		m.taken[f.Key] = true
	}
}

func (m *messageFiles) discardUntaken(ctx context.Context, h *DelegatedHost) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, key := range m.made {
		if m.taken[key] {
			continue
		}
		if err := h.Discard(ctx, key); err != nil {
			xlog.Warn("add-on messages: could not delete a staged file; the sweep removes it later", "error", err)
		}
	}
}

// line names the files that the host itself does not send, in the language of
// the add-on's text; "" when it sends them all or there is none.
func (m *messageFiles) line(text string) string {
	if len(m.results) == 0 || m.copies != nil {
		return ""
	}
	names := make([]string, len(m.results))
	for i, r := range m.results {
		names[i] = r.Name
	}
	return hostmsg.In(hostmsg.Detect(text).Lang).NotSent(names)
}

// text is the text of the message, which names the files that do not go. The
// host sends one message here, so a full text is cut to leave room for that.
func (m *messageFiles) text(text string) string {
	line := m.line(text)
	if line == "" {
		return text
	}
	// Ten names of 255 bytes leave room, so neither is cut away whole.
	return cutText(text, contract.MaxNotifyText-utf8.RuneCountInString(line)-1) + "\n" + line
}

// took records what send n did with its copies. A file is sending when any
// connection takes it; else the reason of the first connection stands. A
// sender that does not answer for each file, as an older frontend, leaves them
// unavailable.
func (m *messageFiles) took(n int, outcomes []contract.MessageFileResult) {
	if m.copies == nil {
		return
	}
	answers := len(outcomes) == len(m.results)
	for i := range m.results {
		r := &m.results[i]
		state, reason := contract.MessageFileNamed, contract.FileReasonUnavailable
		if answers {
			switch o := outcomes[i]; {
			case o.State == contract.MessageFileSending:
				state, reason = o.State, ""
			case o.State == contract.MessageFileNamed && o.Reason != "":
				reason = o.Reason
			}
		}
		switch {
		case state == contract.MessageFileSending:
			r.State, r.Reason = state, ""
			m.taken[m.copies[n][i].Key] = true
		case r.State != contract.MessageFileSending && !m.answered:
			r.Reason = reason
		}
	}
	m.answered = true
}

// close ends the request: the open files, and the copies that nothing took.
func (m *messageFiles) close() {
	for _, f := range m.open {
		_ = f.Close()
	}
	if m.discard != nil {
		m.discard()
	}
}
