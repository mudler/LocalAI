// Package nodes is the one list of the kinds of step a host offers. Each
// kind lives in its own folder below this one and is added here; no kind
// registers itself.
package nodes

import (
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/addon"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/agent"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/decision"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/extractor"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/filter"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/inbox"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/paths"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/send"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/start"
)

// Registry returns a Registry with every kind.
func Registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, start.New())
	node.Register(r, agent.New())
	node.Register(r, addon.New())
	node.Register(r, paths.New())
	node.Register(r, filter.New())
	node.Register(r, extractor.New())
	node.Register(r, decision.New())
	node.Register(r, inbox.New())
	node.Register(r, send.New())
	return r
}
