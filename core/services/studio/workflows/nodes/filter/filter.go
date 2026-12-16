// Package filter is the Filter step: the run goes on past it only when its
// conditions hold. On a list, it keeps the items that match and gives them
// on, and the run goes on only when one does.
//
// The conditions are the typed conditions of "Only when" and of Paths. They
// read any field of the data of the steps before, also inside a result
// whose fields are not declared: the value is read as its JSON kind says
// when the step runs. The step has no effect outside the run.
package filter

import (
	"context"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Kind is the id of the kind.
const Kind = "filter"

// The out fields: Passed is what came in, when the conditions hold; Items
// and Count are the kept items of a list and how many they are.
const (
	Passed = "passed"
	Items  = "items"
	Count  = "count"
)

// Value is the field under which an item that is not a record is tested:
// for a list of texts, a condition on "value" tests each text.
const Value = "value"

// MaxConditions is the most conditions a step has.
const MaxConditions = 20

// Config is the config of a Filter step.
type Config struct {
	// When are the conditions, all of which must hold (or any, with Any).
	When []fields.Condition `json:"when"`
	Any  bool               `json:"any,omitempty"`
	// Items, when set, is the dot path of a list in the inputs. The
	// conditions then test each item, with paths inside the item.
	Items string `json:"items,omitempty"`
}

type kind struct{}

// New returns the Filter kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.filter", Version: 1, Gate: true}
}

func (kind) Validate(c Config, _ node.Env) []node.Problem {
	var out []node.Problem
	if len(c.When) == 0 {
		out = append(out, node.Problem{Field: "when", Code: "filter.no_condition", Message: "add at least one condition"})
	}
	if len(c.When) > MaxConditions {
		out = append(out, node.Problem{Field: "when", Code: "filter.too_many", Message: fmt.Sprintf("a Filter step has at most %d conditions", MaxConditions)})
	}
	if c.Items != "" && !fields.DotPath(c.Items) {
		out = append(out, node.Problem{Field: "items", Code: "filter.bad_items", Message: "the list is named by a dot path, such as result.messages"})
	}
	for i, cond := range c.When {
		if _, err := fields.Compile(cond); err != nil {
			out = append(out, node.Problem{Field: fmt.Sprintf("when.%d", i), Code: "filter.bad_condition", Message: err.Error()})
		}
	}
	return out
}

func (kind) Ports(c Config, _ node.Env) (in, out []fields.Field) {
	if c.Items != "" {
		head, _, nested := strings.Cut(c.Items, ".")
		t := fields.List
		if nested {
			t = fields.Any // a list inside a value: a record, or a result that declares nothing
		}
		return []fields.Field{{Path: head, Type: t}}, []fields.Field{{Path: Items, Type: fields.List}, {Path: Count, Type: fields.Number}}
	}
	return fields.InputsOf(c.When), []fields.Field{{Path: Passed, Type: fields.Record}}
}

func (kind) Effects(Config, node.Env) node.Effects { return node.Effects{} }

func (kind) Run(_ context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	set, err := fields.CompileAll(c.When)
	if err != nil {
		return node.Result{}, err
	}
	now := env.Now()
	holds := func(doc any) bool {
		if c.Any {
			return set.Any(doc, now)
		}
		return set.All(doc, now)
	}
	doc := map[string]any(in)
	if doc == nil {
		doc = map[string]any{}
	}
	if c.Items == "" {
		if holds(doc) {
			return node.Result{Out: node.Values{Passed: doc}}, nil
		}
		return node.Result{Out: node.Values{}, Skip: []string{Passed}}, nil
	}
	var list []any
	if v, _, ok := fields.Lookup(doc, c.Items); ok && v != nil {
		l, isList := v.([]any)
		if !isList {
			return node.Result{}, fmt.Errorf("filter: %q is not a list", c.Items)
		}
		list = l
	}
	kept := []any{}
	for _, item := range list {
		subject := item
		if _, ok := item.(map[string]any); !ok {
			subject = map[string]any{Value: item}
		}
		if holds(subject) {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		return node.Result{Out: node.Values{}, Skip: []string{Items, Count}}, nil
	}
	return node.Result{Out: node.Values{Items: kept, Count: len(kept)}}, nil
}
