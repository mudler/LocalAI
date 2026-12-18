package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// This file gives the steps of a workflow run what they need from the host:
// the fields of its start, its agents, the tools of the add-ons, the
// messaging connections and the Inbox (node.Env).

// env is the engine's Env: the host interfaces. The engine adds the grants
// and the start trigger of the workflow version.
func (w *Workflows) env(workflows.Run) node.Env {
	e := node.Env{Inbox: workflowInbox{w}, Start: workflowStart{w}, Agents: workflowAgents{w},
		Addons: workflowAddons{w}, Messages: workflowMessages{w}}
	// A nil interface means the host has none; a nil func must not become a
	// non-nil interface.
	if w.o.Extract != nil {
		e.Extractor = workflowExtractor{w.o.Extract}
	}
	if w.o.Decide != nil {
		e.Decider = workflowDecider{w.o.Decide}
	}
	return e
}

// --- the models -----------------------------------------------------------------

type workflowExtractor struct {
	f func(context.Context, node.ExtractRequest) (string, error)
}

func (e workflowExtractor) Extract(ctx context.Context, r node.ExtractRequest) (string, error) {
	return e.f(ctx, r)
}

type workflowDecider struct {
	f func(context.Context, string, *schema.SystemOneRequest) (*schema.SystemOneResponse, error)
}

func (d workflowDecider) Decide(ctx context.Context, model string, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error) {
	return d.f(ctx, model, req)
}

// --- the start ------------------------------------------------------------------

type workflowStart struct{ w *Workflows }

// Fields are the fields that the start of a workflow delivers: those of its
// add-on event from the catalog, {time, schedule} for a schedule and {path,
// name} for a file, and the fields the owner set on a webhook. A workflow
// without a trigger declares none. ok is false when the trigger or its
// add-on cannot be read.
func (s workflowStart) Fields(owner, triggerID string) ([]fields.Field, bool) {
	ctx := context.Background()
	if triggerID == "" {
		return nil, true
	}
	h := s.w.svc.triggers
	if h == nil {
		return nil, false
	}
	t, err := h.o.Store.GetTrigger(ctx, triggerID)
	if err != nil || principal(t.Owner) != principal(owner) {
		return nil, false
	}
	switch t.Kind {
	case triggers.KindSchedule:
		return []fields.Field{{Path: "time", Type: fields.Time}, {Path: "schedule", Type: fields.Text}}, true
	case triggers.KindFile:
		return []fields.Field{{Path: "path", Type: fields.Text}, {Path: "name", Type: fields.Text}}, true
	}
	if h.o.Catalog == nil {
		return webhookFields(t.Fields), true
	}
	srcs, err := h.catalogFor(ctx, owner)
	if err != nil {
		return nil, false
	}
	for _, src := range srcs {
		if !strings.EqualFold(src.ID, t.Source) {
			continue
		}
		// An add-on the owner may not use is answered as one that is not
		// installed: its declared fields stay hidden.
		switch err := h.addonAccess(ctx, owner, src.ID); {
		case errors.Is(err, connectors.ErrForbidden):
			return webhookFields(t.Fields), true
		case err != nil:
			return nil, false
		}
		d, ok := contract.Capabilities{Events: src.Events}.FindEvent(t.EventType)
		if !ok {
			return nil, false
		}
		return eventFields(contract.EffectiveFields(d)), true
	}
	// A source that is no installed add-on is a webhook: its fields are the
	// person's own.
	return webhookFields(t.Fields), true
}

// webhookFields are the fields the owner set on a webhook, as the fields of
// a step. A field inside another (contact.email) is given whole by the
// first segment of its path, a record, as the start gives top-level values.
func webhookFields(fs []triggers.DataField) []fields.Field {
	out := []fields.Field{}
	seen := map[string]int{}
	for _, f := range fs {
		head, _, nested := strings.Cut(f.Path, ".")
		if head == "" {
			continue
		}
		t, items := f.Type, f.Items
		if nested {
			t, items = fields.Record, ""
		}
		if i, ok := seen[head]; ok {
			if nested {
				out[i].Type, out[i].Items = fields.Record, ""
			}
			continue
		}
		seen[head] = len(out)
		out = append(out, fields.Field{Path: head, Type: t, Items: items, Label: f.Label, Description: f.Description, Example: f.Example})
	}
	return out
}

// eventFields turns the fields of an add-on event into the fields of a step.
func eventFields(fs []contract.EventField) []fields.Field {
	out := make([]fields.Field, 0, len(fs))
	for _, f := range fs {
		ff := fields.Field{Path: f.Path, Type: fields.Type(f.Type), Items: fields.Type(f.Items), Label: localizedMap(&f.Label)}
		if f.Description != nil {
			ff.Description = localizedMap(f.Description)
		}
		if len(f.Example) > 0 {
			if v, err := fields.Decode(f.Example); err == nil {
				ff.Example = v
			}
		}
		if len(f.Fields) > 0 {
			ff.Fields = eventFields(f.Fields)
		}
		out = append(out, ff)
	}
	return out
}

func localizedMap(l *contract.Localized) map[string]string {
	if l == nil || (l.Text == "" && len(l.ByLanguage) == 0) {
		return nil
	}
	out := map[string]string{}
	for k, v := range l.ByLanguage {
		out[k] = v
	}
	if l.Text != "" && out["en"] == "" {
		out["en"] = l.Text
	}
	return out
}

// --- the agents -----------------------------------------------------------------

type workflowAgents struct{ w *Workflows }

func (a workflowAgents) Agent(owner, id string) (node.AgentInfo, error) {
	ag, err := a.w.svc.Agent(context.Background(), owner, id)
	if err != nil {
		return node.AgentInfo{}, err
	}
	return node.AgentInfo{ID: ag.ID, Name: ag.Name, Takes: ag.Inputs, Gives: ag.Outputs, Addons: ag.Addons}, nil
}

// Start opens a chat of the agent bound to the step and sends the first
// message. The turn runs on this frontend, never on a chat worker, so that
// give_result reaches the workflows host; after a restart it resumes as any
// unattended turn does.
func (a workflowAgents) Start(ctx context.Context, turn node.AgentTurn) (string, error) {
	w := a.w
	s := w.svc
	title := "Automation step"
	if ag, err := s.Agent(ctx, turn.Owner, turn.Agent); err == nil {
		title = ag.Name + " (automation)"
	}
	rec, err := s.CreateAs(ctx, turn.Owner, CreateInput{Title: title, AgentID: turn.Agent},
		Origin{Kind: session.OriginWorkflow, ID: agentOrigin(turn.Run, turn.Step, turn.Item)})
	if errors.Is(err, ErrAgentPaused) {
		// Not ErrUnavailable: the step must not be tried again by itself.
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("%w: %v", node.ErrUnavailable, err)
	}
	if err := w.sendTurn(ctx, turn.Owner, rec.ID, turn, turn.Message); err != nil {
		return "", err
	}
	return rec.ID, nil
}

// sendTurn sends a message to the chat of an agent step and watches the
// turn it starts: its end signals the step.
func (w *Workflows) sendTurn(ctx context.Context, owner, chatID string, turn node.AgentTurn, msg string) error {
	s := w.svc
	events, cancel, err := s.Events(ctx, owner, chatID)
	if err != nil {
		return err
	}
	w.mu.Lock()
	select {
	case <-w.done:
		w.mu.Unlock()
		cancel()
		return errors.New("studio: the workflows host is closing")
	default:
	}
	w.wg.Add(1)
	w.mu.Unlock()
	if _, err := s.SendWithFiles(context.WithoutCancel(ctx), owner, chatID, msg, nil); err != nil {
		cancel()
		w.wg.Done()
		return err
	}
	go w.superviseAgent(owner, chatID, turn, events, cancel)
	return nil
}

func (a workflowAgents) State(ctx context.Context, owner, chatID string) (node.AgentState, error) {
	w := a.w
	w.mu.Lock()
	given, ok := w.tests[chatID]
	delete(w.tests, chatID)
	w.mu.Unlock()
	if ok {
		return node.AgentState{Given: given}, nil
	}
	info, err := w.svc.Turn(ctx, owner, chatID)
	if err != nil {
		return node.AgentState{}, err
	}
	st := node.AgentState{Running: info.Running || info.WillResume}
	// The calls of the agent that wait for a person, or were answered.
	rec, err := w.svc.getChatRaw(ctx, owner, chatID)
	switch {
	case errors.Is(err, session.ErrNotFound):
	case err != nil:
		return node.AgentState{}, err
	default:
		if err := w.heldState(ctx, rec, &st); err != nil {
			return node.AgentState{}, err
		}
	}
	if st.Running || st.Held || st.Refused != "" {
		return st, nil
	}
	switch info.Last {
	case store.TurnFailed:
		st.Failed = "the turn failed"
	case store.TurnStopped:
		st.Failed = "the turn was stopped"
	case store.TurnInterrupted:
		st.Failed = "the turn was interrupted"
	}
	st.Answer = w.svc.finalText(ctx, chatID)
	return st, nil
}

func (a workflowAgents) Stop(ctx context.Context, owner, chatID string) {
	if err := a.w.svc.Stop(ctx, owner, chatID); err != nil {
		a.w.log.Warn("studio: could not stop the chat of an agent step", "chat", chatID, "error", err)
	}
}

// --- the add-ons ----------------------------------------------------------------

type workflowAddons struct{ w *Workflows }

// Tool finds a tool in the catalog of the add-ons. A tool only the add-on's
// page may call is never a step, and a person has no tool of an add-on they
// may not use.
func (a workflowAddons) Tool(owner, addonID, name string) (node.AddonTool, bool) {
	h := a.w.svc.triggers
	if h == nil || h.o.Catalog == nil || h.addonAccess(context.Background(), owner, addonID) != nil {
		return node.AddonTool{}, false
	}
	srcs, err := h.catalogFor(context.Background(), owner)
	if err != nil {
		return node.AddonTool{}, false
	}
	for _, src := range srcs {
		if src.ID != addonID {
			continue
		}
		for _, t := range src.Tools {
			if t.Name != name || t.UIOnly {
				continue
			}
			in, req := schemaInputs(t.InputSchema)
			return node.AddonTool{Addon: addonID, Name: name, Kind: t.Kind, Approval: t.Approval, Inputs: in, Required: req,
				Effects: slices.Clone(t.Effects), Idempotent: t.Idempotent, Output: eventFields(t.Output)}, true
		}
	}
	return node.AddonTool{}, false
}

func (a workflowAddons) Call(ctx context.Context, owner, addonID, name string, args json.RawMessage, key string) (json.RawMessage, error) {
	if a.w.o.CallAddon == nil {
		return nil, fmt.Errorf("%w: add-ons are not available", node.ErrUnavailable)
	}
	return a.w.o.CallAddon(ctx, owner, addonID, name, args, key)
}

// schemaInputs reads the top-level properties of a tool's input schema as
// the inputs of a step, in the order of the schema. A schema with a property
// that cannot be read gives no inputs.
func schemaInputs(raw json.RawMessage) ([]fields.Field, []string) {
	props, required, err := fields.ParseSchema(raw)
	if err != nil {
		return nil, nil
	}
	var out []fields.Field
	for _, p := range props {
		f := p.Field
		if f.Items == fields.List {
			f.Items = ""
		}
		out = append(out, f)
	}
	return out, required
}

// --- the messaging connections ------------------------------------------------

type workflowMessages struct{ w *Workflows }

func (m workflowMessages) Send(ctx context.Context, owner, connection, channel, text, limit string) (string, error) {
	conns := m.w.svc.connectors
	if conns == nil {
		return "", errors.New("connections to messaging apps are off on this server")
	}
	var where string
	_, err := conns.sendToOwner(ctx, ownerSend{
		Owner: owner, Connection: connection, Channel: channel, Text: text, Kind: SendWorkflowRun,
		Limit: principal(owner) + "\x00" + limit,
		OnSent: func(b connectors.Binding, cn connectors.Channel, _ bool) {
			where = fmt.Sprintf("the channel %s of the connection %q", channelName(cn), b.Name)
		},
	})
	if errors.Is(err, errSendRate) {
		return "", fmt.Errorf("this automation has sent %d messages in the last %d minutes, the most it may", studioSendMax, int(studioSendWindow.Minutes()))
	}
	return where, err
}

// --- the Inbox ------------------------------------------------------------------

type workflowInbox struct{ w *Workflows }

// Post adds a row to the owner's Inbox, once for a key. A run that keeps no
// content writes a row without its text.
func (i workflowInbox) Post(ctx context.Context, n node.Note) error {
	svc := i.w.svc
	if svc.d.Notify == nil {
		return errors.New("the Inbox is off on this server")
	}
	kind, status := notify.KindRunEnded, notify.StatusOK
	if n.Attention {
		kind = notify.KindNeedsAttention
	}
	title, body := n.Title, n.Body
	if !privacy.Allows(ctx, privacy.StoreContent) {
		title, body = "An automation has a result", ""
	}
	row := notify.Notification{Principal: n.Owner, Kind: kind, Status: status, Source: notify.SourceTrigger, Title: title, Body: body}
	if n.Key == "" {
		_, err := svc.d.Notify.Add(ctx, row)
		return err
	}
	row.Key = "workflow-step:" + n.Key
	_, _, err := svc.d.Notify.Upsert(ctx, row, notify.ModeOnce)
	return err
}
