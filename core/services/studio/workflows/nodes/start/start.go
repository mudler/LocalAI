// Package start is the Start step of a workflow: it gives the fields of the
// object that the start of the run delivered (an add-on event, a webhook
// call, a schedule or a file) to the steps after it.
//
// Its out ports are the fields of the start as the host knows them, from
// the catalog of the add-ons or from the fields the person declared for a
// webhook. The kind has no list of fields of its own: nothing about an
// add-on is written here.
package start

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Kind is the id of the kind.
const Kind = "start"

// Config is the config of a Start step. What a start delivers is set on its
// trigger. Moved is for the start of a watch: the workflow also starts when
// only the time of an item moves (the watch moves its reminder in any case).
type Config struct {
	Moved bool `json:"moved,omitempty"`
}

// ErrNoStart is returned when the host gave the step no Start.
var ErrNoStart = errors.New("start: the host cannot tell what the start delivers")

type kind struct{}

// New returns the Start kind.
func New() node.Node[Config] { return kind{} }

func (kind) Info() node.Info {
	return node.Info{Kind: Kind, Label: "automations.kinds.start", Version: 1}
}

func (kind) Validate(_ Config, env node.Env) []node.Problem {
	if env.Start == nil {
		return []node.Problem{{Code: "start.unknown", Message: "the host cannot tell what the start delivers"}}
	}
	if _, ok := env.Start.Fields(env.Owner, env.StartTrigger); !ok {
		return []node.Problem{{Code: "start.unavailable", Message: "the start of this workflow is not available now: its add-on may not be installed"}}
	}
	return nil
}

func (kind) Ports(_ Config, env node.Env) (in, out []fields.Field) {
	if env.Start == nil {
		return nil, nil
	}
	fs, _ := env.Start.Fields(env.Owner, env.StartTrigger)
	return nil, fs
}

// Effects: the step only reads the received data.
func (kind) Effects(Config, node.Env) node.Effects { return node.Effects{} }

// Run gives each declared field that the received data holds. A field that
// is missing is left out, so a line from it gives nothing.
func (k kind) Run(_ context.Context, env node.Env, c Config, _ node.Values) (node.Result, error) {
	if env.Start == nil {
		return node.Result{}, ErrNoStart
	}
	_, fs := k.Ports(c, env)
	out := node.Values{}
	var doc any = map[string]any(env.Event)
	for _, f := range fs {
		if v, _, ok := fields.Lookup(doc, f.Path); ok {
			out[f.Path] = v
		}
	}
	return node.Result{Out: out}, nil
}
