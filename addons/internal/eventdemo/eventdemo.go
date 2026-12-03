// SPDX-License-Identifier: MIT

// Package eventdemo is a made-up add-on that is never shipped. It declares one
// emitted and one watched event with typed fields of every kind, a dynamic
// field and setup choices, and it serves them with the SDK events package
// only. Tests use it to prove that a new add-on with events needs no host
// code: the host must find everything in its manifest.
package eventdemo

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/pkg/addons/sdk/hostclient"
	"github.com/mudler/LocalAI/pkg/addons/sdk/idle"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

//go:embed manifest.json
var manifestJSON []byte

// Manifest returns the manifest of the add-on.
func Manifest() []byte { return manifestJSON }

// The event types of the add-on.
const (
	TaskCreated  = "event-demo.task.created"
	PingReceived = "event-demo.ping.received"
)

// Ping is one message of the made-up outside source.
type Ping struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	At     string `json:"at"`
	Urgent bool   `json:"urgent"`
	Size   int    `json:"size"`
	// Mood is a dynamic field: a person defines it in the source.
	Mood string `json:"mood,omitempty"`
}

// Runtime serves the tool task-add and the /events route.
type Runtime struct {
	idle.Runtime
	*events.Watcher
	emitter *events.Emitter

	mu    sync.Mutex
	tasks int
	pings map[string][]Ping // by channel
}

// New returns the runtime. host may be nil: the tool then checks its event
// and sends nothing.
func New(host events.HostOps) (*Runtime, error) {
	m, err := contract.ParseManifest(manifestJSON)
	if err != nil {
		return nil, err
	}
	decls := m.Capabilities.Events
	r := &Runtime{Watcher: events.NewWatcher(decls), emitter: events.NewEmitter(decls, host), pings: map[string][]Ping{}}
	err = r.Handle(PingReceived, events.Source{Current: r.current, Poll: r.poll, Describe: r.describe})
	return r, err
}

// Run is the entry point of the executable.
func Run(args []string) int {
	return protocol.Run(args, func(s protocol.Startup) contract.Runtime {
		var host events.HostOps
		if c := hostclient.New(s); c != nil {
			host = c
		}
		rt, err := New(host)
		if err != nil {
			return idle.Runtime{}
		}
		return rt
	})
}

// Send adds a ping to a channel of the outside source, as if someone sent it.
func (r *Runtime) Send(channel string, p Ping) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pings[channel] = append(r.pings[channel], p)
}

// Act runs the tool task-add: it adds a task and reports it.
func (r *Runtime) Act(ctx context.Context, env contract.Envelope) (contract.Result, error) {
	tool, err := protocol.ToolOf(env)
	if err != nil {
		return contract.Result{}, err
	}
	if tool != "task-add" {
		return contract.Result{}, protocol.ErrBadRequest
	}
	var a struct {
		Title  string `json:"title"`
		Points int    `json:"points"`
	}
	if err := json.Unmarshal(env.Request.Arguments, &a); err != nil || a.Title == "" {
		return contract.Result{}, protocol.ErrBadRequest
	}
	payload, err := r.AddTask(ctx, env.Request.OperationID, a.Title, a.Points)
	if err != nil {
		return contract.Result{}, err
	}
	return contract.Result{Payload: payload}, nil
}

// AddTask adds a task and emits its event for the live call operationID. It
// returns the payload of the event.
func (r *Runtime) AddTask(ctx context.Context, operationID, title string, points int) (json.RawMessage, error) {
	r.mu.Lock()
	r.tasks++
	id := "t" + strconv.Itoa(r.tasks)
	r.mu.Unlock()
	task := map[string]any{"id": id, "title": title, "points": points, "done": false,
		"due": time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC).Format(time.RFC3339), "tags": []string{"demo"},
		"people": []map[string]string{{"name": "Sam", "email": "sam@example.com"}}}
	payload := map[string]any{"task": task}
	raw, err := r.emitter.Check(TaskCreated, payload)
	if err != nil {
		return nil, err
	}
	if err := r.emitter.Emit(ctx, operationID, TaskCreated, payload, id); err != nil {
		return nil, err
	}
	return raw, nil
}

// cursor is the number of pings of the channel already seen.
type cursor struct {
	Seen int `json:"seen"`
}

func (r *Runtime) current(_ context.Context, req contract.EventsRequest) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return events.EncodeCursor(cursor{Seen: len(r.pings[req.Setup["channel"]])})
}

func (r *Runtime) poll(_ context.Context, req contract.EventsRequest, c string) (events.Batch, error) {
	var cur cursor
	if err := events.DecodeCursor(c, &cur); err != nil {
		return events.Batch{}, err
	}
	channel := req.Setup["channel"]
	r.mu.Lock()
	list := append([]Ping(nil), r.pings[channel]...)
	r.mu.Unlock()
	if cur.Seen > len(list) {
		cur.Seen = len(list)
	}
	var b events.Batch
	for i := cur.Seen; i < len(list); i++ {
		p := list[i]
		if req.Setup["importance"] == "urgent" && !p.Urgent {
			continue
		}
		after, err := events.EncodeCursor(cursor{Seen: i + 1})
		if err != nil {
			return events.Batch{}, err
		}
		b.Events = append(b.Events, events.Event{Payload: map[string]any{"ping": p}, DedupeKey: fmt.Sprintf("%s:%s", channel, p.ID), Cursor: after})
	}
	var err error
	b.Cursor, err = events.EncodeCursor(cursor{Seen: len(list)})
	return b, err
}

func (r *Runtime) describe(context.Context, contract.EventsRequest) (contract.EventsResponse, error) {
	l := func(en, it string) contract.Localized {
		return contract.Localized{ByLanguage: map[string]string{"en": en, "it": it}}
	}
	return contract.EventsResponse{
		Fields: []contract.EventField{{Path: "ping.mood", Type: contract.FieldText, Label: l("Mood", "Umore"),
			Description: &contract.Localized{ByLanguage: map[string]string{"en": "A mood the person set.", "it": "Un umore scelto dalla persona."}},
			Example:     json.RawMessage(`"happy"`)}},
		Choices: map[string][]contract.EventChoice{"channel": {{ID: "general", Label: l("General", "Generale")}, {ID: "alerts", Label: l("Alerts", "Avvisi")}}},
	}, nil
}
