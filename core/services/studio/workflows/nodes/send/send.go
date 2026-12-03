// Package send is the "Send message" step: it writes a text to a channel of
// one of the owner's messaging connections.
//
// It reuses the talk-back of the chats (node.Messages): only a connection of
// the owner that is on and may write in channels, only a channel the owner
// approved, the send limits, and the server switch that turns talk-back off.
// The workflow must hold act.send. The text can hold placeholders such as
// {summary}; each one is a text input of the step.
package send

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/template"
)

// Kind is the id of the kind.
const Kind = "send"

// MaxText is the longest message, in characters, after the placeholders
// are filled; a longer one is cut.
const MaxText = 4000

// Config is the config of a Send message step.
type Config struct {
	// Connection is the id of a messaging connection of the owner, and
	// Channel the id of one of its channels.
	Connection string `json:"connection"`
	Channel    string `json:"channel"`
	Text       string `json:"text"`
}

// ErrNoMessages is returned when the host gave the step no Messages.
var ErrNoMessages = errors.New("send: the host cannot send messages for this run")

type kind struct{}

// New returns the Send message kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.send", Version: 1}
}

// LimitKey is the key of the send limit of a workflow, within the limits of
// its owner.
func LimitKey(workflowID string) string { return "workflow\x00" + workflowID }

func (kind) Validate(c Config, env node.Env) []node.Problem {
	var out []node.Problem
	if strings.TrimSpace(c.Connection) == "" {
		out = append(out, node.Problem{Field: "connection", Code: "send.no_connection", Message: "choose the connection to write to"})
	}
	if strings.TrimSpace(c.Channel) == "" {
		out = append(out, node.Problem{Field: "channel", Code: "send.no_channel", Message: "choose the channel to write in"})
	}
	if strings.TrimSpace(c.Text) == "" {
		out = append(out, node.Problem{Field: "text", Code: "send.no_text", Message: "write the message"})
	}
	if strings.ContainsAny(c.Connection+c.Channel, "/\r\n\t") {
		out = append(out, node.Problem{Field: "channel", Code: "send.bad_target", Message: "the connection or the channel is not valid"})
	}
	if !env.Holds(node.GrantSend) {
		out = append(out, node.Problem{Code: "send.no_grant", Message: "the workflow does not hold the permission to send messages (act.send)"})
	}
	return out
}

func (kind) Ports(c Config, _ node.Env) (in, out []fields.Field) {
	return template.Inputs(c.Text), nil
}

// Port drops the connection and the channel, which belong to one account.
func (kind) Port(cfg map[string]any, _ node.Porting) {
	delete(cfg, "connection")
	delete(cfg, "channel")
}

// Effects: the step sends, to the one channel of its config. A message is
// not taken back, so an unclear failure is not tried again.
func (kind) Effects(c Config, _ node.Env) node.Effects {
	return node.Effects{Sends: true}
}

func (kind) Run(ctx context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	if env.Messages == nil {
		return node.Result{}, ErrNoMessages
	}
	if !env.Holds(node.GrantSend) {
		return node.Result{}, errors.New("send: the workflow does not hold the permission to send messages")
	}
	text := render(c, in)
	if strings.TrimSpace(text) == "" {
		return node.Result{}, errors.New("send: the message is empty")
	}
	if _, err := env.Messages.Send(ctx, env.Owner, c.Connection, c.Channel, text, LimitKey(env.Workflow)); err != nil {
		return node.Result{}, fmt.Errorf("send: %w", err)
	}
	return node.Result{}, nil
}

// Test gives the message that Run would send, as the outputs "to" and
// "text", and sends nothing.
func (kind) Test(_ context.Context, _ node.Env, c Config, in node.Values) (node.Result, error) {
	return node.Result{Out: node.Values{"to": c.Connection + "/" + c.Channel, "text": render(c, in)}}, nil
}

func render(c Config, in node.Values) string {
	return template.Cut(template.Fill(c.Text, in), MaxText)
}
