// Package paths is the Paths step: it sends a run down the first path whose
// conditions hold, or down "Anything else". The paths not taken are skipped,
// and so are the steps that only they lead to.
//
// The step has no effect outside the run. Its inputs are the first segments
// of the paths its conditions read, so a condition on "message.from.address"
// takes the input "message". Each path gives the inputs as one record, so a
// line from a path carries the data on.
package paths

import (
	"context"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Kind is the id of the kind.
const Kind = "paths"

// Else is the out field of "Anything else".
const Else = "else"

// MaxPaths is the most paths a step has, "Anything else" not counted.
const MaxPaths = 20

// Config is the config of a Paths step.
type Config struct {
	Paths []Path `json:"paths"`
	// Else adds "Anything else", taken when no path is.
	Else bool `json:"else,omitempty"`
	// Every takes every path whose conditions hold, not only the first.
	Every bool `json:"every,omitempty"`
}

// Path is one way out of the step.
type Path struct {
	// ID is the out field of the path.
	ID string `json:"id"`
	// Label is the name the user gave the path.
	Label string `json:"label,omitempty"`
	// When are the conditions of the path, all of which must hold (or any,
	// with Any).
	When []fields.Condition `json:"when"`
	Any  bool               `json:"any,omitempty"`
}

type kind struct{}

// New returns the Paths kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.paths", Version: 1, Gate: true}
}

func (kind) Validate(c Config, _ node.Env) []node.Problem {
	var out []node.Problem
	if len(c.Paths) == 0 {
		out = append(out, node.Problem{Field: "paths", Code: "paths.none", Message: "add at least one path"})
	}
	if len(c.Paths) > MaxPaths {
		out = append(out, node.Problem{Field: "paths", Code: "paths.too_many", Message: fmt.Sprintf("a Paths step has at most %d paths", MaxPaths)})
	}
	seen := map[string]bool{}
	for i, p := range c.Paths {
		at := fmt.Sprintf("paths.%d", i)
		switch {
		case p.ID == "" || strings.Contains(p.ID, "."):
			out = append(out, node.Problem{Field: at + ".id", Code: "paths.bad_id", Message: "a path needs an id without dots"})
		case p.ID == Else:
			out = append(out, node.Problem{Field: at + ".id", Code: "paths.reserved_id", Message: `"else" is the id of "Anything else"`})
		case seen[p.ID]:
			out = append(out, node.Problem{Field: at + ".id", Code: "paths.duplicate_id", Message: fmt.Sprintf("two paths have the id %q", p.ID)})
		}
		seen[p.ID] = true
		if len(p.When) == 0 {
			out = append(out, node.Problem{Field: at + ".when", Code: "paths.no_condition", Message: "a path needs at least one condition"})
		}
		for j, cond := range p.When {
			if _, err := fields.Compile(cond); err != nil {
				out = append(out, node.Problem{Field: fmt.Sprintf("%s.when.%d", at, j), Code: "paths.bad_condition", Message: err.Error()})
			}
		}
	}
	return out
}

func (kind) Ports(c Config, _ node.Env) (in, out []fields.Field) {
	var conds []fields.Condition
	for _, p := range c.Paths {
		conds = append(conds, p.When...)
	}
	in = fields.InputsOf(conds)
	for _, p := range c.Paths {
		if p.ID == "" || p.ID == Else {
			continue
		}
		out = append(out, fields.Field{Path: p.ID, Type: fields.Record})
	}
	if c.Else {
		out = append(out, fields.Field{Path: Else, Type: fields.Record})
	}
	return in, out
}

func (kind) Effects(Config, node.Env) node.Effects { return node.Effects{} }

func (kind) Run(_ context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	doc := map[string]any(in)
	if doc == nil {
		doc = map[string]any{}
	}
	now := env.Now()
	var res node.Result
	res.Out = node.Values{}
	taken := false
	for _, p := range c.Paths {
		set, err := fields.CompileAll(p.When)
		if err != nil {
			return node.Result{}, fmt.Errorf("path %q: %w", p.ID, err)
		}
		hit := set.All(doc, now)
		if p.Any {
			hit = set.Any(doc, now)
		}
		if hit && (c.Every || !taken) {
			res.Out[p.ID] = doc
			taken = true
			continue
		}
		res.Skip = append(res.Skip, p.ID)
	}
	if c.Else {
		if taken {
			res.Skip = append(res.Skip, Else)
		} else {
			res.Out[Else] = doc
		}
	}
	return res, nil
}
