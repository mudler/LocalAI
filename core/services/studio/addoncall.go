package studio

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// A direct call of one tool for an add-on (the host operation tool.call). No
// model runs and no chat is made. The tool is one that a run of the delegated
// agent would have: ticked by the person, of the same source and definition
// as when they ticked it, and not refused by the act policy of such a run. On
// top of that it must be known to only read.

var (
	// ErrAddonToolNotAllowed means the person did not tick a tool of that name
	// for the agent, or the tool is gone or changed since.
	ErrAddonToolNotAllowed = errors.New("studio: the tool is not allowed for this add-on")
	// ErrAddonToolWrites means the tool is not known to only read.
	ErrAddonToolWrites = errors.New("studio: the tool is not known to only read")
)

// addonCallable says whether tool.call may run t. A tool that nobody
// classified is not ReadOnly, so MCP and connector tools are refused. A
// Private tool only reads, but what it reads is the person's own files,
// documents or collections: it would hand them to the add-on with no model
// between, so it is refused too.
// The page tools only read, but act on the window of a chat, and there is none.
func addonCallable(t session.Tool) bool {
	return t.ReadOnly && !t.Private && !t.ActRefused && !addonRunNever[t.Name] && t.Name != openPageName && t.Name != pageErrorsName
}

// CallAddonTool runs one reading tool of the owner's agent for the
// delegation. failed is true when the tool ran and returned an error; the
// error itself is logged and not returned, as it can hold details of the
// server.
func (s *Service) CallAddonTool(ctx context.Context, owner, delegationID, agentID, name string, args json.RawMessage) (output string, failed bool, err error) {
	if s.d.Agents == nil || s.d.AddonRunPolicy == nil {
		return "", false, ErrAgentsOff
	}
	if err := s.addonRunOwnerOK(ctx, owner); err != nil {
		return "", false, err
	}
	pol, ok, err := s.d.AddonRunPolicy(ctx, owner, delegationID, agentID)
	if err != nil {
		return "", false, err
	}
	i := slices.IndexFunc(pol.Tools, func(t AddonRunTool) bool { return t.Name == name })
	if !ok || pol.AgentID == "" || pol.AgentID != agentID || i < 0 {
		return "", false, ErrAddonToolNotAllowed
	}
	ticked := pol.Tools[i]
	ctx, _, tools, done, err := s.addonRunBuild(ctx, owner, agentID, delegationID)
	if errors.Is(err, agents.ErrNotFound) || errors.Is(err, ErrAgentNotOwner) {
		return "", false, ErrAddonRunAgentGone
	}
	if err != nil {
		return "", false, err
	}
	defer done()
	// The first of a name, as in the list the person chose from.
	j := slices.IndexFunc(tools, func(t session.Tool) bool { return t.Name == name })
	if j < 0 || !ticked.Same(addonRunToolOf(tools[j])) {
		return "", false, ErrAddonToolNotAllowed
	}
	if delegations.Excludes(pol.Excluded, addonRunToolOf(tools[j]).Ref(), presentTools(tools)) {
		return "", false, ErrAddonToolNotAllowed
	}
	if !addonCallable(tools[j]) {
		return "", false, ErrAddonToolWrites
	}
	output, err = tools[j].Run(ctx, args)
	if err != nil {
		s.log.Warn("studio: a tool that an add-on called failed", "tool", name, "error", privacy.Redact(ctx, err.Error()))
		return "The tool failed.", true, nil
	}
	return output, false, nil
}
