// Package addon is the add-on step: it calls one tool of an installed
// add-on with the step's inputs, outside any chat, and gives its result.
//
// The tool, its inputs and its kind come from the host's catalog of the
// add-ons (node.Addons): nothing about an add-on is written here. Fixed
// arguments are part of the config; a line into an input of the same name
// replaces the fixed value. A fixed text argument may hold {placeholders}:
// each is an input of its own, filled into the text, so a value can mix
// fixed words with fields of the steps before.
package addon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/template"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Kind is the id of the kind.
const Kind = "addon"

// Result is the one output of the step: the result of the tool.
const Result = "result"

// Config is the config of an add-on step.
type Config struct {
	Addon string `json:"addon"`
	Tool  string `json:"tool"`
	// Args are fixed arguments of the call.
	Args map[string]any `json:"args,omitempty"`
}

// ErrNoAddons is returned when the host gave the step no Addons.
var ErrNoAddons = errors.New("addon: the host cannot call add-ons for this run")

type kind struct{}

// New returns the add-on kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.addon", Version: 1}
}

// Port records the add-on the step needs and scrubs its fixed arguments.
func (kind) Port(cfg map[string]any, p node.Porting) {
	if id, _ := cfg["addon"].(string); id != "" {
		p.NeedAddon(id)
	}
	if args, ok := cfg["args"].(map[string]any); ok {
		cfg["args"] = p.Scrub(args)
	}
}

func tool(c Config, env node.Env) (node.AddonTool, bool) {
	if env.Addons == nil {
		return node.AddonTool{}, false
	}
	return env.Addons.Tool(env.Owner, c.Addon, c.Tool)
}

// reads tells whether a tool of this kind only reads.
func reads(kind string) bool { return kind == contract.ToolKindRead || kind == contract.ToolKindSchema }

func (kind) Validate(c Config, env node.Env) []node.Problem {
	if c.Addon == "" || c.Tool == "" {
		return []node.Problem{{Field: "tool", Code: "addon.no_tool", Message: "choose the add-on and the tool the step calls"}}
	}
	t, ok := tool(c, env)
	if !ok {
		return []node.Problem{{Field: "tool", Code: "addon.unknown_tool", Message: fmt.Sprintf("the add-on %q has no tool %q, or it is not installed", c.Addon, c.Tool)}}
	}
	var out []node.Problem
	for _, k := range sortedKeys(c.Args) {
		if _, ok := fields.Find(t.Inputs, k); !ok {
			out = append(out, node.Problem{Field: "args." + k, Code: "addon.unknown_arg", Message: fmt.Sprintf("the tool takes no argument %q", k)})
		}
	}
	if !reads(t.Kind) && !env.Holds(node.GrantAddons+":"+c.Addon) {
		out = append(out, node.Problem{Field: "tool", Code: "addon.no_grant", Message: fmt.Sprintf("the workflow does not hold the permission to act with the add-on %q (act.addons)", c.Addon)})
	}
	return out
}

func (kind) Ports(c Config, env node.Env) (in, out []fields.Field) {
	t, ok := tool(c, env)
	if !ok {
		return nil, nil
	}
	// A tool that declares its output gives a record with those fields, so
	// the next steps can pick them.
	return inputs(c, t), []fields.Field{{Path: Result, Type: fields.Record, Fields: t.Output}}
}

// inputs are the tool's inputs, then one text input for each placeholder of
// the fixed text arguments that is not already one of them.
func inputs(c Config, t node.AddonTool) []fields.Field {
	extra := template.Inputs(placeholderTexts(c)...)
	// An argument the owner fixed is no input: no line, and no value an
	// approver adds, can replace it.
	out := slices.DeleteFunc(slices.Clone(t.Inputs), func(f fields.Field) bool {
		_, fixed := c.Args[f.Path]
		return fixed
	})
	for _, f := range extra {
		if !slices.ContainsFunc(out, func(x fields.Field) bool { return x.Path == f.Path }) {
			out = append(out, f)
		}
	}
	return out
}

// placeholderTexts are the fixed text arguments, in the order of their keys.
func placeholderTexts(c Config) []string {
	var out []string
	for _, k := range sortedKeys(c.Args) {
		if s, ok := c.Args[k].(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Effects: a tool that reads changes nothing. Any other tool does what it
// declares; one that declares no effects, or that cannot be looked up now,
// counts as one that may send or delete, so the approval check fails closed. A tool that declares itself
// idempotent may be retried after an unclear failure, as the step passes the
// same key on every attempt.
func (kind) Effects(c Config, env node.Env) node.Effects {
	t, ok := tool(c, env)
	if !ok {
		return node.Effects{Writes: true, Sends: true, Deletes: true}
	}
	if reads(t.Kind) {
		return node.Effects{Reads: true}
	}
	if len(t.Effects) == 0 {
		return node.Effects{Writes: true, Sends: true, Deletes: true, Idempotent: t.Idempotent}
	}
	return node.Effects{Writes: true, Sends: slices.Contains(t.Effects, contract.EffectSends), Deletes: slices.Contains(t.Effects, contract.EffectDeletes),
		Idempotent: t.Idempotent}
}

// args gives the arguments of the call: the fixed ones with their
// placeholders filled, and the tool's inputs over them. An input that only
// fills a placeholder is not an argument.
func args(c Config, t node.AddonTool, in node.Values) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range c.Args {
		if s, ok := v.(string); ok {
			v = template.Fill(s, in)
		}
		out[k] = v
	}
	for k, v := range in {
		if _, fixed := c.Args[k]; fixed {
			continue
		}
		if _, ok := fields.Find(t.Inputs, k); ok && v != nil {
			out[k] = v
		}
	}
	var missing []string
	for _, r := range t.Required {
		if _, ok := out[r]; !ok {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("addon: the call needs %s", strings.Join(missing, ", "))
	}
	return out, nil
}

func (kind) Run(ctx context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	if env.Addons == nil {
		return node.Result{}, ErrNoAddons
	}
	t, ok := tool(c, env)
	if !ok {
		return node.Result{}, fmt.Errorf("%w: the add-on %q or its tool %q is not available", node.ErrUnavailable, c.Addon, c.Tool)
	}
	if !reads(t.Kind) && !env.Holds(node.GrantAddons+":"+c.Addon) {
		return node.Result{}, fmt.Errorf("addon: the workflow does not hold the permission to act with %q", c.Addon)
	}
	a, err := args(c, t, in)
	if err != nil {
		return node.Result{}, err
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return node.Result{}, err
	}
	res, err := env.Addons.Call(ctx, env.Owner, c.Addon, c.Tool, raw, env.Key)
	if err != nil {
		return node.Result{}, err
	}
	return node.Result{Out: node.Values{Result: record(res)}}, nil
}

// Test calls a tool that only reads. For any other tool it gives the call
// it would make, and calls nothing.
func (k kind) Test(ctx context.Context, env node.Env, c Config, in node.Values) (node.Result, error) {
	t, ok := tool(c, env)
	if ok && reads(t.Kind) {
		return k.Run(ctx, env, c, in)
	}
	if !ok {
		return node.Result{}, fmt.Errorf("%w: the add-on %q or its tool %q is not available", node.ErrUnavailable, c.Addon, c.Tool)
	}
	a, err := args(c, t, in)
	if err != nil {
		return node.Result{}, err
	}
	return node.Result{Out: node.Values{Result: map[string]any{"would_call": c.Addon + "/" + c.Tool, "arguments": a}}}, nil
}

// record reads the result of a tool as a record: a JSON object as it is,
// any other value as {"value": ...}.
func record(raw json.RawMessage) map[string]any {
	doc, err := fields.Decode(raw)
	if err != nil {
		return map[string]any{"value": string(raw)}
	}
	if m, ok := doc.(map[string]any); ok {
		return m
	}
	return map[string]any{"value": doc}
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
