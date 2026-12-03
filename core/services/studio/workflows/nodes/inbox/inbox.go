// Package inbox is the "Send to Inbox" step: it writes one row to the
// owner's Inbox with a title and a message.
//
// The title and the message can hold placeholders such as {summary}. Each
// placeholder is an input of the step, so the editor draws a port for it
// and a line fills it. A text, number or yes/no value is written as it is,
// and a list or a record as compact JSON.
package inbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/template"
)

// Kind is the id of the kind.
const Kind = "inbox"

// Limits of the text, in runes, after the placeholders are filled. They
// are those of an Inbox row.
const (
	MaxTitle   = 140
	MaxMessage = 320
)

// Config is the config of a Send to Inbox step.
type Config struct {
	Title   string `json:"title"`
	Message string `json:"message,omitempty"`
	// Attention files the row as one that waits for the owner, not as a
	// plain result.
	Attention bool `json:"attention,omitempty"`
}

// ErrNoInbox is returned when the host gave the step no Inbox.
var ErrNoInbox = errors.New("inbox: the host has no Inbox for this run")

type kind struct{}

// New returns the Send to Inbox kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.inbox", Version: 1}
}

func (kind) Validate(c Config, _ node.Env) []node.Problem {
	var out []node.Problem
	if strings.TrimSpace(c.Title) == "" {
		out = append(out, node.Problem{Field: "title", Code: "inbox.no_title", Message: "the Inbox row needs a title"})
	}
	if utf8.RuneCountInString(c.Title) > MaxTitle {
		out = append(out, node.Problem{Field: "title", Code: "inbox.long_title", Message: fmt.Sprintf("the title is longer than %d characters", MaxTitle)})
	}
	if utf8.RuneCountInString(c.Message) > MaxMessage {
		out = append(out, node.Problem{Field: "message", Code: "inbox.long_message", Message: fmt.Sprintf("the message is longer than %d characters", MaxMessage)})
	}
	return out
}

func (kind) Ports(c Config, _ node.Env) (in, out []fields.Field) {
	return template.Inputs(c.Title, c.Message), nil
}

// Effects: the row is the owner's own, so it needs no approval, and its key
// makes a second post the same row, so a retry is safe.
func (kind) Effects(Config, node.Env) node.Effects {
	return node.Effects{Writes: true, Idempotent: true}
}

func (kind) Run(ctx context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	if env.Inbox == nil {
		return node.Result{}, ErrNoInbox
	}
	n := render(env, c, in)
	if err := env.Inbox.Post(ctx, n); err != nil {
		return node.Result{}, fmt.Errorf("inbox: post: %w", err)
	}
	return node.Result{}, nil
}

// Test gives the row that Run would write, as the outputs "title" and
// "message", and writes nothing.
func (kind) Test(_ context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	n := render(env, c, in)
	return node.Result{Out: node.Values{"title": n.Title, "message": n.Body}}, nil
}

func render(env node.Env, c Config, in node.Values) node.Note {
	return node.Note{
		Owner:     env.Owner,
		Key:       env.Key,
		Title:     template.Cut(template.Fill(c.Title, in), MaxTitle),
		Body:      template.Cut(template.Fill(c.Message, in), MaxMessage),
		Attention: c.Attention,
	}
}
