// Package decision is the Decision step: a native decision model reads one
// input as JSON and answers questions about it. The input is an agent's
// free-text answer, the "record" of a JSON Extractor, or any other output.
//
// A text input is wrapped as the JSON state {"input": "<text>"}; a record is
// used as it is. That state is what the SystemOneRequest carries. After the
// answers are checked, the step merges them into a copy of the input and
// gives it as the "json" record, so the data is filtered and mutated as JSON
// by the steps after it (Filter, Paths). Each question is also an out port of
// its own: a choice gives a text, a score a number (zero included), an
// extraction a text. "details" holds the confidences, kept apart from zero
// when the model gives none.
//
// The request, the model call and its validation are the host's
// DecisionRunner (core/backend); this kind only builds the request from the
// config and checks what comes back, before anything reaches a Filter.
package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Kind is the id of the kind.
const Kind = "decision"

// The in port and the fixed out ports. A question may not take these ids.
const (
	Input   = "input"
	JSON    = "json"
	Details = "details"
)

// Question types of the editor.
const (
	Choice  = "choice"
	Score   = "score"
	Extract = "extract"
)

// MaxQuestions is the most questions a step asks (the limit of the native
// request).
const MaxQuestions = 64

// Option is one choice of a Choice question.
type Option struct {
	Key         string `json:"key"`
	Description string `json:"description,omitempty"`
}

// Question is one question of the step. Its ID is also its out port.
type Question struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	// Options are the named choices of a Choice question, at least two.
	Options []Option `json:"options,omitempty"`
	// Levels are the ordered descriptions of a Score question, at least two;
	// the score is a number along them.
	Levels []string `json:"levels,omitempty"`
	// Required fails the step when the model gives no answer for it (an
	// extraction that finds no text); otherwise the port is left out.
	Required bool `json:"required,omitempty"`
}

// Config is the config of a Decision step.
type Config struct {
	// Model is a model that declares the decisions usecase.
	Model     string     `json:"model"`
	Questions []Question `json:"questions"`
}

// ErrNoDecider is returned when the host gave the step no Decider.
var ErrNoDecider = errors.New("decision: the host cannot run decision models for this run")

type kind struct{}

// New returns the Decision kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.decision", Version: 1}
}

func (kind) Validate(c Config, _ node.Env) []node.Problem {
	var out []node.Problem
	add := func(field, code, msg string) { out = append(out, node.Problem{Field: field, Code: code, Message: msg}) }
	if strings.TrimSpace(c.Model) == "" {
		add("model", "decision.no_model", "choose the decision model")
	}
	if len(c.Questions) == 0 {
		add("questions", "decision.no_question", "add at least one question")
	}
	if len(c.Questions) > MaxQuestions {
		add("questions", "decision.too_many", fmt.Sprintf("a Decision step has at most %d questions", MaxQuestions))
	}
	seen := map[string]bool{}
	for i, q := range c.Questions {
		at := fmt.Sprintf("questions.%d", i)
		switch {
		case strings.TrimSpace(q.ID) == "" || !fields.DotPath(q.ID) || strings.Contains(q.ID, ".") || q.ID != strings.TrimSpace(q.ID):
			add(at, "decision.bad_id", fmt.Sprintf("question %d needs an id of one word, such as route", i+1))
		case q.ID == Input || q.ID == JSON || q.ID == Details:
			add(at, "decision.reserved", fmt.Sprintf("%q is the name of a port of the step", q.ID))
		case seen[q.ID]:
			add(at, "decision.duplicate", fmt.Sprintf("the id %q is used twice", q.ID))
		}
		seen[q.ID] = true
		if strings.TrimSpace(q.Instructions) == "" {
			add(at, "decision.no_instructions", fmt.Sprintf("question %q needs instructions", q.ID))
		}
		switch q.Type {
		case Choice:
			keys := map[string]bool{}
			for _, o := range q.Options {
				if strings.TrimSpace(o.Key) == "" || keys[o.Key] {
					add(at, "decision.bad_option", fmt.Sprintf("question %q: option keys are not blank and not repeated", q.ID))
					break
				}
				keys[o.Key] = true
			}
			if len(q.Options) < 2 {
				add(at, "decision.few_options", fmt.Sprintf("question %q needs at least two options", q.ID))
			}
		case Score:
			if len(q.Levels) < 2 {
				add(at, "decision.few_levels", fmt.Sprintf("question %q needs at least two levels", q.ID))
			}
			for _, l := range q.Levels {
				if strings.TrimSpace(l) == "" {
					add(at, "decision.bad_level", fmt.Sprintf("question %q: a level has no description", q.ID))
					break
				}
			}
		case Extract:
		default:
			add(at, "decision.bad_type", fmt.Sprintf("question %q has an unknown type %q", q.ID, q.Type))
		}
	}
	return out
}

func (kind) Ports(c Config, _ node.Env) (in, out []fields.Field) {
	in = []fields.Field{{Path: Input, Type: fields.Any}}
	details := []fields.Field{}
	for _, q := range c.Questions {
		conf := fields.Field{Path: "confidence", Type: fields.Number}
		switch q.Type {
		case Score:
			out = append(out, fields.Field{Path: q.ID, Type: fields.Number})
			details = append(details, fields.Field{Path: q.ID, Type: fields.Record, Fields: []fields.Field{conf}})
		case Extract:
			out = append(out, fields.Field{Path: q.ID, Type: fields.Text})
			spans := fields.Field{Path: "entities", Type: fields.List, Items: fields.Record, Fields: []fields.Field{
				{Path: "text", Type: fields.Text}, {Path: "start", Type: fields.Number}, {Path: "end", Type: fields.Number}, conf}}
			details = append(details, fields.Field{Path: q.ID, Type: fields.Record, Fields: []fields.Field{conf, spans}})
		default:
			out = append(out, fields.Field{Path: q.ID, Type: fields.Text})
			details = append(details, fields.Field{Path: q.ID, Type: fields.Record, Fields: []fields.Field{conf}})
		}
	}
	// json is the input with the answers merged in: its fields depend on the
	// input, so they are not declared and a Filter reads them as they are.
	out = append(out, fields.Field{Path: JSON, Type: fields.Record}, fields.Field{Path: Details, Type: fields.Record, Fields: details})
	return in, out
}

func (kind) Effects(Config, node.Env) node.Effects { return node.Effects{Reads: true} }

// State is the JSON state of the decision for an input: a record as it is,
// any other value (a text, a number, a list) as {"input": value}. The first
// result is the object that the answers are merged into.
func State(v any) (map[string]any, error) {
	switch x := v.(type) {
	case nil:
		return nil, errors.New("decision: there is no input")
	case map[string]any:
		if len(x) == 0 {
			return nil, errors.New("decision: the input record is empty")
		}
		return x, nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil, errors.New("decision: the input text is empty")
		}
	}
	return map[string]any{Input: v}, nil
}

// Request builds the native request of a config on a state.
func Request(c Config, state map[string]any) (*schema.SystemOneRequest, error) {
	raw, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("decision: the input is not JSON: %w", err)
	}
	qs := make(map[string]schema.SystemOneQuestion, len(c.Questions))
	for _, q := range c.Questions {
		ins, _ := json.Marshal(q.Instructions)
		sq := schema.SystemOneQuestion{Instructions: ins}
		switch q.Type {
		case Choice:
			opts := make(map[string]string, len(q.Options))
			for _, o := range q.Options {
				opts[o.Key] = o.Description
			}
			sq.Type = Choice
			sq.Criteria, err = json.Marshal(opts)
		case Score:
			sq.Type = Score
			sq.Criteria, err = json.Marshal(q.Levels)
		default:
			sq.Type = "noul"
		}
		if err != nil {
			return nil, err
		}
		qs[q.ID] = sq
	}
	return &schema.SystemOneRequest{State: raw, Questions: qs, Model: c.Model}, nil
}

func (k kind) Run(ctx context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	if err := ctx.Err(); err != nil {
		return node.Result{}, err
	}
	if env.Decider == nil {
		return node.Result{}, ErrNoDecider
	}
	if probs := k.Validate(c, env); len(probs) > 0 {
		return node.Result{}, fmt.Errorf("decision: %s", probs[0].Message)
	}
	state, err := State(in[Input])
	if err != nil {
		return node.Result{}, err
	}
	req, err := Request(c, state)
	if err != nil {
		return node.Result{}, err
	}
	resp, err := env.Decider.Decide(ctx, c.Model, req)
	if err != nil {
		return node.Result{}, err
	}
	if resp == nil {
		return node.Result{}, errors.New("decision: the model gave no response")
	}
	return merge(c, state, resp.Answers)
}

// Test has no effect outside the run, as Run.
func (k kind) Test(ctx context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	return k.Run(ctx, env, c, in)
}

// merge checks every answer against its question and builds the outputs.
func merge(c Config, state map[string]any, answers map[string]schema.SystemOneAnswer) (node.Result, error) {
	merged := make(map[string]any, len(state)+len(c.Questions))
	for k, v := range state {
		merged[k] = v
	}
	out := node.Values{}
	details := map[string]any{}
	for _, q := range c.Questions {
		a, ok := answers[q.ID]
		if !ok {
			return node.Result{}, fmt.Errorf("decision: the model gave no answer to %q", q.ID)
		}
		d := map[string]any{}
		var val any
		switch q.Type {
		case Choice:
			if a.Choice == nil {
				return node.Result{}, fmt.Errorf("decision: the answer to %q is not a choice", q.ID)
			}
			if !hasOption(q, *a.Choice) {
				return node.Result{}, fmt.Errorf("decision: the model chose %q for %q, which is not one of its options", *a.Choice, q.ID)
			}
			val = *a.Choice
		case Score:
			if a.Score == nil || math.IsNaN(*a.Score) || math.IsInf(*a.Score, 0) {
				return node.Result{}, fmt.Errorf("decision: the answer to %q has no score", q.ID)
			}
			val = *a.Score // zero is a score
		default:
			spans := make([]any, 0, len(a.Entities))
			best := -1
			for i, e := range a.Entities {
				spans = append(spans, map[string]any{"text": e.Text, "start": e.Start, "end": e.End, "confidence": float64(e.Confidence)})
				if strings.TrimSpace(e.Text) != "" && (best < 0 || e.Confidence > a.Entities[best].Confidence) {
					best = i
				}
			}
			d["entities"] = spans
			if best >= 0 {
				val = a.Entities[best].Text
				d["confidence"] = float64(a.Entities[best].Confidence)
			} else if q.Required {
				why := "found no text"
				if a.Noul != nil {
					why = "gave only a probability, so this model cannot extract text"
				}
				return node.Result{}, fmt.Errorf("decision: the model %s for the required %q", why, q.ID)
			}
		}
		if q.Type != Extract && a.Confidence != nil {
			d["confidence"] = *a.Confidence
		}
		details[q.ID] = d
		if val != nil {
			out[q.ID] = val
			merged[q.ID] = val
		}
	}
	out[JSON], out[Details] = merged, details
	return node.Result{Out: out}, nil
}

func hasOption(q Question, key string) bool {
	for _, o := range q.Options {
		if o.Key == key {
			return true
		}
	}
	return false
}
