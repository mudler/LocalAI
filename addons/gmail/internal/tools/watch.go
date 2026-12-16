// SPDX-License-Identifier: MIT
package tools

// The "message received" event: the host polls it, with the connection a
// person chose, for the messages added under one label or the whole mailbox.
// The event holds headers and the snippet, never the body, and nothing in the
// mailbox changes. The cursor is a history ID. The service keeps history only
// for a while: when the cursor is too old, the add-on goes on from now and
// says so.

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	gmail "github.com/mudler/LocalAI/addons/gmail"
	"github.com/mudler/LocalAI/addons/gmail/internal/gmailapi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// MessageReceived is the declared event of a new message.
const MessageReceived = "gmail.message.received"

const (
	setupLabel    = "label"
	profilePath   = "/gmail/v1/users/me/profile"
	historyPath   = "/gmail/v1/users/me/history"
	watchTimeout  = 25 * time.Second
	maxHistory    = 10 // pages of one poll
	maxPeople     = 20
	maxFiles      = 20
	maxLabelsList = 200
)

// notReceived are the labels of messages that did not arrive.
var notReceived = []string{"DRAFT", "SPAM", "TRASH"}

var allMail = contract.Localized{ByLanguage: map[string]string{"en": "All mail", "it": "Tutta la posta",
	"de": "Alle Nachrichten", "es": "Todos los correos", "fr": "Tous les messages", "pt-BR": "Todos os e-mails",
	"zh-CN": "所有邮件", "ko": "전체보관함", "id": "Semua email"}}

// Watcher returns the watcher of the add-on.
func (r *Runtime) Watcher() (*events.Watcher, error) {
	m, err := contract.ParseManifest(gmail.Manifest)
	if err != nil {
		return nil, err
	}
	w := events.NewWatcher(m.Capabilities.Events)
	return w, w.Handle(MessageReceived, events.Source{Current: r.watchCurrent, Poll: r.watchPoll, Describe: r.watchDescribe})
}

type historyCursor struct {
	ID string `json:"h"`
	// Skip is how many messages of the first record after ID are reported
	// already: a record can add more than a poll holds.
	Skip int `json:"o,omitempty"`
}

// watchCall is one request of the host, with the access token it gave.
func (r *Runtime) watchCall(ctx context.Context, req contract.EventsRequest) *call {
	return &call{ctx: ctx, r: r, token: req.Credential}
}

func watchError(err error) error {
	if errors.Is(err, gmailapi.ErrUnauthorized) {
		return contract.ErrCredentialRejected
	}
	return err
}

// mayWatch reports whether the connection allows a label. An empty list
// allows nothing.
func mayWatch(resources []string, l label) bool {
	for _, k := range resources {
		if strings.EqualFold(k, AllKey) || strings.EqualFold(k, l.ID) || strings.EqualFold(k, l.Name) ||
			strings.EqualFold(k, strings.ReplaceAll(l.Name, " ", "-")) {
			return true
		}
	}
	return false
}

// watched checks the chosen label against the connection and returns its ID,
// or "" for the whole mailbox.
func (c *call) watched(req contract.EventsRequest) (string, error) {
	want := req.Setup[setupLabel]
	refused := fmt.Errorf("%w: the connection does not allow this label", protocol.ErrBadRequest)
	if strings.EqualFold(want, AllKey) {
		if !slices.ContainsFunc(req.Resources, func(k string) bool { return strings.EqualFold(k, AllKey) }) {
			return "", refused
		}
		return "", nil
	}
	ls, err := c.labels()
	if err != nil {
		return "", watchError(err)
	}
	for _, l := range ls {
		if l.ID == want && mayWatch(req.Resources, l) {
			return l.ID, nil
		}
	}
	return "", refused
}

func (r *Runtime) watchDescribe(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	ls, err := r.watchCall(ctx, req).labels()
	if err != nil {
		return contract.EventsResponse{}, watchError(err)
	}
	var choices []contract.EventChoice
	if slices.ContainsFunc(req.Resources, func(k string) bool { return strings.EqualFold(k, AllKey) }) {
		choices = append(choices, contract.EventChoice{ID: AllKey, Label: allMail})
	}
	for _, l := range ls {
		name := cleanLine(l.Name, contract.MaxEventLabelChars)
		if len(choices) == maxLabelsList || name == "" || len(l.ID) > contract.MaxEventChoiceID || l.ID == "SENT" ||
			l.ID == "UNREAD" || slices.Contains(notReceived, l.ID) || !mayWatch(req.Resources, l) {
			continue
		}
		choices = append(choices, contract.EventChoice{ID: l.ID, Label: contract.Localized{Text: name}})
	}
	return contract.EventsResponse{Choices: map[string][]contract.EventChoice{setupLabel: choices}}, nil
}

// now is the cursor of the present moment.
func (c *call) now() (string, error) {
	var out struct {
		HistoryID string `json:"historyId"`
	}
	if err := c.r.API.GetJSON(c.ctx, c.token, profilePath, nil, &out); err != nil {
		return "", watchError(err)
	}
	return events.EncodeCursor(historyCursor{ID: out.HistoryID})
}

func (r *Runtime) watchCurrent(ctx context.Context, req contract.EventsRequest) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	c := r.watchCall(ctx, req)
	if _, err := c.watched(req); err != nil {
		return "", err
	}
	return c.now()
}

// added is a message added after the cursor, and the cursor that is safe once
// it is handled.
type added struct {
	id    string
	after historyCursor
}

// history lists, oldest first, at most a poll of added messages and where to
// go on. It stops between two history records, and inside one only when that
// record alone is more than a poll.
func (c *call) history(scope string, cur historyCursor) ([]added, historyCursor, error) {
	var out []added
	seen := map[string]bool{}
	at, page, skip := cur.ID, "", cur.Skip
	for range maxHistory {
		v := url.Values{"startHistoryId": {cur.ID}, "historyTypes": {"messageAdded"}, "maxResults": {"100"}}
		if scope != "" {
			v.Set("labelId", scope)
		}
		if page != "" {
			v.Set("pageToken", page)
		}
		var res struct {
			History []struct {
				ID            string `json:"id"`
				MessagesAdded []struct {
					Message struct {
						ID string `json:"id"`
					} `json:"message"`
				} `json:"messagesAdded"`
			} `json:"history"`
			HistoryID     string `json:"historyId"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := c.r.API.GetJSON(c.ctx, c.token, historyPath, v, &res); err != nil {
			return nil, historyCursor{}, err
		}
		for _, h := range res.History {
			var ids []string
			for _, a := range h.MessagesAdded {
				if id := a.Message.ID; idShape.MatchString(id) && !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
			done := 0
			if len(ids) > 0 {
				done, skip = min(skip, len(ids)), 0
				ids = ids[done:]
			}
			if len(out)+len(ids) > contract.MaxPollEvents {
				if len(out) > 0 {
					return out, historyCursor{ID: at}, nil
				}
				// One record larger than a poll: the rest comes next.
				for i, id := range ids[:contract.MaxPollEvents] {
					out = append(out, added{id, historyCursor{ID: at, Skip: done + i + 1}})
				}
				return out, out[len(out)-1].after, nil
			}
			for i, id := range ids {
				out = append(out, added{id, historyCursor{ID: at, Skip: done + i + 1}})
			}
			at = h.ID
			if len(ids) > 0 {
				out[len(out)-1].after = historyCursor{ID: at}
			}
		}
		if res.NextPageToken == "" {
			if res.HistoryID != "" {
				at = res.HistoryID
			}
			return out, historyCursor{ID: at}, nil
		}
		page = res.NextPageToken
	}
	return out, historyCursor{ID: at, Skip: skip}, nil
}

func (r *Runtime) watchPoll(ctx context.Context, req contract.EventsRequest, cursor string) (events.Batch, error) {
	var cur historyCursor
	if err := events.DecodeCursor(cursor, &cur); err != nil {
		return events.Batch{}, err
	}
	if _, err := strconv.ParseUint(cur.ID, 10, 64); err != nil || cur.Skip < 0 {
		return events.Batch{}, fmt.Errorf("%w: unknown cursor", protocol.ErrBadRequest)
	}
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	c := r.watchCall(ctx, req)
	scope, err := c.watched(req)
	if err != nil {
		return events.Batch{}, err
	}
	list, next, err := c.history(scope, cur)
	if errors.Is(err, gmailapi.ErrNotFound) {
		now, err := c.now()
		return events.Batch{Cursor: now, Reset: true}, err
	}
	if err != nil {
		return events.Batch{}, watchError(err)
	}
	names := map[string]string{}
	if len(list) > 0 {
		ls, err := c.labels()
		if err != nil {
			return events.Batch{}, watchError(err)
		}
		for _, l := range ls {
			names[l.ID] = l.Name
		}
	}
	var b events.Batch
	for _, a := range list {
		m, err := c.rawMessage(a.id, "full")
		if errors.Is(err, gmailapi.ErrNotFound) {
			continue // removed since
		}
		if err != nil {
			return events.Batch{}, watchError(err)
		}
		has := func(id string) bool { return slices.Contains(m.LabelIDs, id) }
		if slices.ContainsFunc(notReceived, has) || (has("SENT") && !has("INBOX")) {
			continue
		}
		after, err := events.EncodeCursor(a.after)
		if err != nil {
			return events.Batch{}, err
		}
		b.Events = append(b.Events, events.Event{Payload: map[string]any{"message": eventMessage(m, names)}, DedupeKey: a.id, Cursor: after})
	}
	b.Cursor, err = events.EncodeCursor(next)
	return b, err
}

type person struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

// people reads an address header. A header it cannot read gives nobody.
func people(header string) []person {
	out := []person{}
	list, err := (&mail.AddressParser{WordDecoder: wordDecoder}).ParseList(header)
	if err != nil {
		return out
	}
	for _, a := range list[:min(len(list), maxPeople)] {
		out = append(out, person{Name: cleanLine(a.Name, 100), Address: cleanLine(a.Address, 254)})
	}
	return out
}

type eventMail struct {
	ID            string   `json:"id"`
	Thread        string   `json:"thread,omitempty"`
	From          *person  `json:"from,omitempty"`
	To            []person `json:"to"`
	Cc            []person `json:"cc"`
	Subject       string   `json:"subject"`
	Date          string   `json:"date,omitempty"`
	Snippet       string   `json:"snippet"`
	Labels        []string `json:"labels"`
	HasAttachment bool     `json:"has_attachment"`
	Files         []string `json:"attachment_names"`
}

// eventMessage is what the event says about a message: text other people
// wrote, each value cut and cleaned.
func eventMessage(m *gMessage, names map[string]string) eventMail {
	h := m.Payload
	out := eventMail{ID: m.ID, Thread: cleanLine(m.ThreadID, 255), To: people(h.header("To")), Cc: people(h.header("Cc")),
		Subject: headerText(h.header("Subject"), 300), Snippet: cleanLine(html.UnescapeString(m.Snippet), 200),
		Labels: []string{}, Files: []string{}}
	if from := people(h.header("From")); len(from) > 0 {
		out.From = &from[0]
	}
	// The time the service took the message, not the one the sender wrote.
	if ms, err := strconv.ParseInt(m.InternalDate, 10, 64); err == nil && ms > 0 && ms < 1<<47 {
		out.Date = time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	for _, id := range m.LabelIDs[:min(len(m.LabelIDs), 50)] {
		name := names[id]
		if name == "" {
			name = id
		}
		out.Labels = append(out.Labels, cleanLine(name, 100))
	}
	files := parseBody(m.Payload).Attachments
	out.HasAttachment = len(files) > 0
	for _, f := range files[:min(len(files), maxFiles)] {
		if n := cleanLine(f.Filename, 160); n != "" {
			out.Files = append(out.Files, n)
		}
	}
	return out
}
