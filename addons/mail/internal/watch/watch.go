// SPDX-License-Identifier: MIT

// Package watch is the "message received" event of the Mail add-on: the host
// polls it, with the connection a person chose, for the messages that arrived
// in one folder. The event holds the envelope and a short snippet, never the
// body, and reading marks nothing as seen.
//
// The cursor is the UIDVALIDITY and the next UID of the folder. When the
// UIDVALIDITY changes, the UIDs mean other messages: the add-on goes on from
// now and says so.
package watch

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	mail "github.com/mudler/LocalAI/addons/mail"
	"github.com/mudler/LocalAI/addons/mail/internal/account"
	"github.com/mudler/LocalAI/addons/mail/internal/dial"
	"github.com/mudler/LocalAI/addons/mail/internal/imapc"
	"github.com/mudler/LocalAI/addons/mail/internal/mimetext"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// EventType is the declared event of a new message.
const EventType = "mail.message.received"

const (
	setupFolder = "folder"
	callTimeout = 25 * time.Second
	maxPeople   = 20
	maxFiles    = 20
	maxFolders  = 200
)

type source struct{ d *dial.Dialer }

// New returns the watcher of the add-on over a dialer.
func New(d *dial.Dialer) (*events.Watcher, error) {
	m, err := contract.ParseManifest(mail.Manifest)
	if err != nil {
		return nil, err
	}
	w := events.NewWatcher(m.Capabilities.Events)
	s := source{d}
	return w, w.Handle(EventType, events.Source{Current: s.current, Poll: s.poll, Describe: s.describe})
}

type cursor struct {
	Validity uint32 `json:"v"`
	Next     uint32 `json:"n"`
}

// open logs in with the connection of the request.
func (s source) open(ctx context.Context, req contract.EventsRequest) (*imapc.Session, account.Account, error) {
	a, err := account.Parse(req.Credential)
	if err != nil {
		return nil, a, fmt.Errorf("%w: %v", protocol.ErrBadRequest, err)
	}
	sess, err := imapc.Open(ctx, s.d, a)
	return sess, a, err
}

func (s source) describe(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	sess, _, err := s.open(ctx, req)
	if err != nil {
		return contract.EventsResponse{}, err
	}
	defer sess.Close()
	folders, err := sess.Folders(ctx)
	if err != nil {
		return contract.EventsResponse{}, err
	}
	var choices []contract.EventChoice
	for _, f := range folders {
		label := mimetext.Line(f.Name, contract.MaxEventLabelChars)
		if len(choices) == maxFolders || label == "" || len(f.Name) > contract.MaxEventChoiceID || mimetext.Line(f.Name, len(f.Name)) != f.Name {
			continue
		}
		choices = append(choices, contract.EventChoice{ID: f.Name, Label: contract.Localized{Text: label}})
	}
	return contract.EventsResponse{Choices: map[string][]contract.EventChoice{setupFolder: choices}}, nil
}

// position opens the folder of the request.
func (s source) position(ctx context.Context, req contract.EventsRequest) (*imapc.Session, account.Account, imapc.Position, error) {
	var p imapc.Position
	folder := req.Setup[setupFolder]
	if folder == "" {
		return nil, account.Account{}, p, fmt.Errorf("%w: choose a folder", protocol.ErrBadRequest)
	}
	sess, a, err := s.open(ctx, req)
	if err != nil {
		return nil, a, p, err
	}
	p, err = sess.Position(ctx, folder)
	if err != nil {
		sess.Close()
		return nil, a, p, err
	}
	return sess, a, p, nil
}

func (s source) current(ctx context.Context, req contract.EventsRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	sess, _, p, err := s.position(ctx, req)
	if err != nil {
		return "", err
	}
	sess.Close()
	return events.EncodeCursor(cursor{p.UIDValidity, p.UIDNext})
}

func (s source) poll(ctx context.Context, req contract.EventsRequest, c string) (events.Batch, error) {
	var cur cursor
	if err := events.DecodeCursor(c, &cur); err != nil {
		return events.Batch{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	sess, a, p, err := s.position(ctx, req)
	if err != nil {
		return events.Batch{}, err
	}
	defer sess.Close()
	if p.UIDValidity != cur.Validity {
		now, err := events.EncodeCursor(cursor{p.UIDValidity, p.UIDNext})
		return events.Batch{Cursor: now, Reset: true}, err
	}
	uids, err := sess.NewUIDs(ctx, max(cur.Next, 1))
	if err != nil {
		return events.Batch{}, err
	}
	next := max(p.UIDNext, cur.Next)
	if len(uids) > 0 {
		next = max(next, uids[len(uids)-1]+1)
	}
	// The oldest first; the rest wait for the next poll.
	if len(uids) > contract.MaxPollEvents {
		uids = uids[:contract.MaxPollEvents]
		next = uids[len(uids)-1] + 1
	}
	var b events.Batch
	for _, uid := range uids {
		m, ok, err := sess.Peek(ctx, uid)
		if err != nil {
			return events.Batch{}, err
		}
		if !ok {
			continue
		}
		after, err := events.EncodeCursor(cursor{cur.Validity, uid + 1})
		if err != nil {
			return events.Batch{}, err
		}
		b.Events = append(b.Events, events.Event{Payload: map[string]any{"message": payload(a.Address, req.Setup[setupFolder], m)},
			DedupeKey: fmt.Sprintf("%d:%d", cur.Validity, uid), Cursor: after})
	}
	b.Cursor, err = events.EncodeCursor(cursor{cur.Validity, next})
	return b, err
}

type person struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

func people(in []imapc.Addr) []person {
	out := []person{}
	for _, a := range in[:min(len(in), maxPeople)] {
		out = append(out, person{Name: mimetext.Line(a.Name, 100), Address: mimetext.Line(a.Address, 254)})
	}
	return out
}

type message struct {
	ID            string   `json:"id"`
	Thread        string   `json:"thread,omitempty"`
	From          *person  `json:"from,omitempty"`
	To            []person `json:"to"`
	Cc            []person `json:"cc"`
	Subject       string   `json:"subject"`
	Date          string   `json:"date,omitempty"`
	Snippet       string   `json:"snippet"`
	Folder        string   `json:"folder"`
	Mailbox       string   `json:"mailbox"`
	HasAttachment bool     `json:"has_attachment"`
	Files         []string `json:"attachment_names"`
}

// payload is what the event says about a message: text other people wrote,
// each value cut and cleaned.
func payload(mailbox, folder string, m imapc.Message) message {
	out := message{ID: strconv.FormatUint(uint64(m.UID), 10), To: people(m.To), Cc: people(m.Cc), Subject: mimetext.Line(m.Subject, 300),
		Snippet: mimetext.Line(m.Body, 200), Folder: folder, Mailbox: mailbox, HasAttachment: len(m.Attachments) > 0, Files: []string{}}
	// The thread is the first message it answers, else itself.
	switch {
	case len(m.References) > 0:
		out.Thread = m.References[0]
	case len(m.InReplyTo) > 0:
		out.Thread = m.InReplyTo[0]
	default:
		out.Thread = m.MessageID
	}
	out.Thread = mimetext.Line(strings.Trim(out.Thread, "<>"), 255)
	if from := people(m.From); len(from) > 0 {
		out.From = &from[0]
	}
	if !m.Date.IsZero() && m.Date.Year() > 0 && m.Date.Year() < 10000 {
		out.Date = m.Date.UTC().Format(time.RFC3339)
	}
	for _, f := range m.Attachments[:min(len(m.Attachments), maxFiles)] {
		if n := mimetext.Line(f.Name, 160); n != "" {
			out.Files = append(out.Files, n)
		}
	}
	return out
}
