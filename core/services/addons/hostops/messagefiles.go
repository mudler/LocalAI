// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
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
	// staged are the copies for the sender, nil when none is made.
	staged   []connectors.OutboundFile
	releases []func()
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
	// os.Root follows a link that stays inside, so a link is refused here.
	if fi, err := dir.Lstat(name); err != nil || !fi.Mode().IsRegular() {
		return nil, errMessageFile
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscallNoFollow|syscallNonBlock, 0)
	if err != nil {
		return nil, errMessageFile
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > contract.MaxMessageFileBytes {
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

// stage copies every file for the sender. A conversation that keeps nothing,
// or a server with no file storage, makes no copy and sends none.
func (m *messageFiles) stage(ctx context.Context, h *DelegatedHost, c Call) error {
	if len(m.open) == 0 {
		return nil
	}
	if !privacy.AllowsLevel(c.Privacy, privacy.StoreContent) {
		m.none(contract.FileReasonPrivate)
		return nil
	}
	if h.Stage == nil {
		return nil
	}
	staged := make([]connectors.OutboundFile, 0, len(m.open))
	for i, f := range m.open {
		// The limit again: the add-on may write on while the host reads.
		sha, size, release, err := h.Stage(ctx, f, contract.MaxMessageFileBytes)
		switch {
		case errors.Is(err, ErrNoFileStore):
			return nil
		case errors.Is(err, workspace.ErrTooLarge):
			return fmt.Errorf("%w (files[%d])", errMessageFile, i)
		case err != nil:
			return fmt.Errorf("copy a file of a message: %w", err)
		}
		m.releases = append(m.releases, release)
		name := m.results[i].Name
		staged = append(staged, connectors.OutboundFile{Name: name, MIME: session.MimeOf(name), SHA: sha, Size: size})
	}
	m.staged = staged
	return nil
}

// line names the files that the host itself does not send, in the language of
// the add-on's text; "" when it sends them all or there is none.
func (m *messageFiles) line(text string) string {
	if len(m.results) == 0 || m.staged != nil {
		return ""
	}
	names := make([]string, len(m.results))
	for i, r := range m.results {
		names[i] = r.Name
	}
	return hostmsg.In(hostmsg.Detect(text).Lang).NotSent(names)
}

// text is the text of the message, which names the files that do not go.
func (m *messageFiles) text(text string) string {
	if line := m.line(text); line != "" {
		return text + "\n" + line
	}
	return text
}

// took records what one connection did with the staged files. A file is
// sending when any connection takes it; else the reason of the first
// connection stands. A sender that does not answer for each file, as an older
// frontend, leaves them unavailable.
func (m *messageFiles) took(outcomes []contract.MessageFileResult) {
	if m.staged == nil {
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
		case r.State != contract.MessageFileSending && !m.answered:
			r.Reason = reason
		}
	}
	m.answered = true
}

// close ends the request: the files and the host's own hold of the copies.
func (m *messageFiles) close() {
	for _, f := range m.open {
		_ = f.Close()
	}
	for _, release := range m.releases {
		release()
	}
}
