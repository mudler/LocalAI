// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"gorm.io/gorm"
)

// The setup of an add-on with the person's saved agents
// (capabilities.delegation.agentSetup). The add-on suggests; only the person,
// in their own browser session, applies a change, to one of their own agents,
// and only a change within the suggestion of the manifest installed now. Undo
// sends the changes that narrow the agent back.

// AgentSetupActView is one act grant that the add-on asks for, with its
// reason in the add-on's words (plain text).
type AgentSetupActView struct {
	Grant   string            `json:"grant" example:"act.addons"`
	Reason  string            `json:"reason" example:"It runs its actions while you are away."`
	Reasons map[string]string `json:"reasons,omitempty"`
	// Widens is always true: each grant lets the agent's unattended runs do
	// more on their own.
	Widens bool `json:"widens"`
}

// AgentSetupSuggestion is what the add-on suggests to change in an agent.
// Instructions is text the add-on wrote: the page shows it as the add-on's
// words, and the person may edit it before it is added.
type AgentSetupSuggestion struct {
	Skills          []string            `json:"skills"`
	Instructions    string              `json:"instructions,omitempty"`
	InstructionsBy  map[string]string   `json:"instructionsByLanguage,omitempty"`
	Acts            []AgentSetupActView `json:"acts"`
	MaxInstructions int                 `json:"maxInstructions" example:"2000"`
}

// AgentSetupHas is what an agent already has of the suggestion: the add-on,
// which suggested skills, whether its instructions contain the suggested text
// (in the default language) and which act grants it holds.
type AgentSetupHas struct {
	Addon        bool     `json:"addon"`
	Skills       []string `json:"skills"`
	Instructions bool     `json:"instructions"`
	Acts         []string `json:"acts"`
}

// AgentSetupUses is where an agent is used: in how many of the person's
// newest chats (chatsMore: there may be more) and automations.
type AgentSetupUses struct {
	Chats       int  `json:"chats"`
	ChatsMore   bool `json:"chatsMore,omitempty"`
	Automations int  `json:"automations"`
}

// AgentSetupAgent is one of the person's own saved agents.
type AgentSetupAgent struct {
	ID   string `json:"id" example:"a1b2c3"`
	Name string `json:"name" example:"Researcher"`
	// Revision is what an apply names, so a change made meanwhile is not
	// overwritten.
	Revision string `json:"revision" example:"2026-12-08T10:00:00.123456Z"`
	// Project says that the agent belongs to a project, which may cap what it
	// keeps.
	Project bool           `json:"project,omitempty"`
	Has     AgentSetupHas  `json:"has"`
	Uses    AgentSetupUses `json:"uses"`
	// Delegated says that the agent works for the add-on now (the
	// delegation), and Roles which of the add-on's roles it has there.
	Delegated bool     `json:"delegated"`
	Roles     []string `json:"roles"`
}

// AgentSetupResponse is the suggestion of an add-on and where each of the
// person's agents stands.
type AgentSetupResponse struct {
	Addon string `json:"addon" example:"helper"`
	// Suggestion is nil when the add-on suggests nothing.
	Suggestion *AgentSetupSuggestion `json:"suggestion"`
	Roles      []DelegationKeyView   `json:"roles"`
	Agents     []AgentSetupAgent     `json:"agents"`
}

// AgentSetupChange is one change: op is addAddon (value: the add-on's ID),
// addSkill (a suggested skill), appendInstructions (the text, as the person
// left it), grant (a suggested act grant), or one that narrows: removeAddon,
// removeSkill, removeInstructions and revoke.
type AgentSetupChange struct {
	Op    string `json:"op" example:"addSkill" enums:"addAddon,addSkill,appendInstructions,grant,removeAddon,removeSkill,removeInstructions,revoke"`
	Value string `json:"value" example:"helper"`
}

// AgentSetupRequest applies changes to one agent, all or none.
type AgentSetupRequest struct {
	Agent    string             `json:"agent" example:"a1b2c3"`
	Revision string             `json:"revision"`
	Changes  []AgentSetupChange `json:"changes"`
}

// AgentSetupUndo is the request that undoes an apply.
type AgentSetupUndo struct {
	Agent    string             `json:"agent"`
	Revision string             `json:"revision"`
	Changes  []AgentSetupChange `json:"changes"`
}

// AgentSetupResult is the agent after an apply.
type AgentSetupResult struct {
	Agent    string `json:"agent"`
	Revision string `json:"revision"`
	// Applied are the changes that took effect: one already in place, or
	// one that a project of the agent does not keep, is not listed.
	Applied []AgentSetupChange `json:"applied"`
	Undo    AgentSetupUndo     `json:"undo"`
	Has     AgentSetupHas      `json:"has"`
	// Reconfirm says that the agent works for the add-on and gained an act
	// grant: its unattended runs hold it only after the person saves the
	// delegation again.
	Reconfirm bool `json:"reconfirm"`
}

// AgentSetupApplied is what AgentSetupDeps.Apply returns.
type AgentSetupApplied struct {
	Revision       string
	Applied, Undo  []AgentSetupChange
	Addons, Skills []string
	Instructions   string
	Acts           []string
}

// AgentSetupWant is the suggestion the agents are compared with.
type AgentSetupWant struct {
	AddonID      string
	Skills       []string
	Instructions string
}

// Errors of AgentSetupDeps.Apply.
var (
	// ErrSetupConflict: the agent is no longer at the revision.
	ErrSetupConflict = errors.New("the agent changed since it was read")
	// ErrSetupRefused: a change cannot be applied as asked.
	ErrSetupRefused = errors.New("the change cannot be applied")
)

// AgentSetupDeps is what the agent setup routes need.
type AgentSetupDeps struct {
	Asks  func(ctx context.Context, a contract.Actor, addonID string) (DelegationAsks, bool, error)
	Store delegations.Store
	Owner func(user string) string
	// States lists the owner's own agents against the suggestion. Nil when
	// the owner cannot use saved agents.
	States func(ctx context.Context, owner string, want AgentSetupWant) ([]AgentSetupAgent, error)
	// Apply applies the changes to one of the owner's own agents in one save.
	// ErrNoAgent: not the owner's agent; ErrSetupConflict; ErrSetupRefused.
	Apply func(ctx context.Context, owner, agent, revision string, changes []AgentSetupChange) (AgentSetupApplied, error)
}

// agentSetupCall reads the caller and the add-on of an agent setup route. The
// add-on must declare capabilities.delegation.
func agentSetupCall(c echo.Context, deps AgentSetupDeps, db *gorm.DB, s settings) (owner, id string, a contract.Actor, asks DelegationAsks, ok bool) {
	privateHeaders(c)
	user, ok := pinUser(c, db)
	if !ok {
		_ = failure(c, 401, "Authentication required")
		return "", "", a, asks, false
	}
	id = c.Param("id")
	if !addonIDParam.MatchString(id) {
		_ = failure(c, 404, "No such add-on")
		return "", "", a, asks, false
	}
	a, err := actor(c, db, s)
	if err != nil {
		_ = failure(c, 401, "Authentication required")
		return "", "", a, asks, false
	}
	asked, found, err := deps.Asks(c.Request().Context(), a, id)
	if err != nil {
		_ = failure(c, 503, "Add-ons unavailable")
		return "", "", a, asks, false
	}
	if !found || asked.Delegation == nil {
		_ = failure(c, 404, "No such add-on")
		return "", "", a, asks, false
	}
	if deps.States == nil || deps.Apply == nil {
		_ = failure(c, 404, "You cannot use saved agents")
		return "", "", a, asks, false
	}
	return deps.Owner(user), id, a, asked, true
}

func suggestionView(d *contract.DelegationCapability) *AgentSetupSuggestion {
	if d == nil || d.AgentSetup == nil {
		return nil
	}
	s := d.AgentSetup
	v := &AgentSetupSuggestion{Skills: slices.Clone(s.Skills), Acts: []AgentSetupActView{}, MaxInstructions: contract.MaxSetupInstructions}
	if v.Skills == nil {
		v.Skills = []string{}
	}
	if s.Instructions != nil {
		v.Instructions, v.InstructionsBy = s.Instructions.Default(), maps.Clone(s.Instructions.ByLanguage)
	}
	for _, act := range s.Acts {
		av := AgentSetupActView{Grant: act.Grant, Widens: true}
		if act.Reason != nil {
			av.Reason, av.Reasons = act.Reason.Default(), maps.Clone(act.Reason.ByLanguage)
		}
		v.Acts = append(v.Acts, av)
	}
	return v
}

// GetAgentSetup returns the suggestion of an add-on and the caller's agents.
// @Summary Read what an add-on suggests for your agents, and where each stands
// @Description Returns what the add-on suggests to change in a saved agent that works for it (capabilities.delegation.agentSetup: the add-on itself, its skills, text for the agent's instructions, and act grants for unattended runs, each with the add-on's reason), the agent roles it declares, and each of the caller's own saved agents with what it already has of the suggestion (has), where it is used (uses: chats and automations), whether it works for the add-on now (delegated) and its roles there. Agents shared with the caller are not listed: the caller cannot change them. All text of the suggestion is the add-on's own, plain text. An add-on that declares no capabilities.delegation, or that the caller cannot see, is 404.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Success 200 {object} AgentSetupResponse "The suggestion and the caller's agents"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 404 {object} AddonErrorResponse "No such add-on, or it declares no setup, or saved agents are off for the caller"
// @Failure 503 {object} AddonErrorResponse "The add-on owner or the agents are unavailable"
// @Router /api/addons/{id}/agent-setup [get]
func GetAgentSetup(deps AgentSetupDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		owner, id, _, asks, ok := agentSetupCall(c, deps, db, s)
		if !ok {
			return nil
		}
		return agentSetupView(c, deps, owner, id, asks)
	}
}

func agentSetupView(c echo.Context, deps AgentSetupDeps, owner, id string, asks DelegationAsks) error {
	ctx := c.Request().Context()
	sug := suggestionView(asks.Delegation)
	want := AgentSetupWant{AddonID: id}
	if sug != nil {
		want.Skills, want.Instructions = sug.Skills, sug.Instructions
	}
	list, err := deps.States(ctx, owner, want)
	if err != nil {
		return failure(c, 503, "Agents unavailable")
	}
	d, _, err := deps.Store.Get(ctx, owner, id)
	if err != nil {
		return failure(c, 503, "Delegations unavailable")
	}
	roles := asks.Delegation.RoleIDs()
	out := AgentSetupResponse{Addon: id, Suggestion: sug, Roles: roleViews(asks.Delegation), Agents: make([]AgentSetupAgent, 0, len(list))}
	for _, ag := range list {
		ag.Roles = []string{}
		if da, ok := d.AgentByID(ag.ID); ok && d.ID != "" {
			ag.Delegated, ag.Roles = true, declaredOnly(da.Roles, roles)
		}
		out.Agents = append(out.Agents, ag)
	}
	return c.JSON(200, out)
}

// checkSetupChanges bounds the changes by the suggestion of the manifest
// installed now. A change that widens the agent must be one the add-on
// suggests; one that narrows it may take back anything of the add-on.
func checkSetupChanges(id string, d *contract.DelegationCapability, changes []AgentSetupChange) string {
	if len(changes) == 0 || len(changes) > maxSetupChanges {
		return fmt.Sprintf("Give 1 to %d changes", maxSetupChanges)
	}
	var sug contract.AgentSetup
	if d != nil && d.AgentSetup != nil {
		sug = *d.AgentSetup
	}
	for _, ch := range changes {
		switch ch.Op {
		case "addAddon", "removeAddon":
			if ch.Value != id {
				return "Only this add-on can be added or removed here"
			}
		case "addSkill":
			if !slices.Contains(sug.Skills, ch.Value) {
				return "That skill is not one the add-on suggests"
			}
		case "removeSkill":
			// Taking back stays possible after a version that no longer
			// suggests the skill, so any skill name is taken: it only
			// narrows, and only the person sends it.
			if ch.Value == "" || len(ch.Value) > 128 {
				return "That is not a skill"
			}
		case "grant":
			if !slices.ContainsFunc(sug.Acts, func(a contract.SetupAct) bool { return a.Grant == ch.Value }) {
				return "That grant is not one the add-on asks for"
			}
		case "revoke":
			if !slices.Contains(contract.SetupActs, ch.Value) {
				return "That is not an act grant"
			}
		case "appendInstructions":
			if sug.Instructions == nil {
				return "The add-on suggests no instructions"
			}
			if !contract.LinedText(ch.Value, contract.MaxSetupInstructions) {
				return fmt.Sprintf("The instructions are 1 to %d characters of plain text", contract.MaxSetupInstructions)
			}
		case "removeInstructions":
			if !contract.LinedText(ch.Value, contract.MaxSetupInstructions) {
				return fmt.Sprintf("The instructions are 1 to %d characters of plain text", contract.MaxSetupInstructions)
			}
		default:
			return "Unknown change"
		}
	}
	return ""
}

// maxSetupChanges bounds the changes of one apply.
const maxSetupChanges = 32

// PostAgentSetup applies changes to one of the caller's agents.
// @Summary Apply the changes you ticked to one of your agents
// @Description Applies a list of changes to one of the caller's own saved agents in one save, all or none: add the add-on (addAddon, value: its ID), add one of the skills it suggests (addSkill), append text to the agent's instructions (appendInstructions: the suggested text as the caller left it, plain text without control or format characters, at most 2000 characters, only when the add-on suggests instructions), and give an act grant it asks for (grant). The changes that narrow the agent (removeAddon of this add-on, removeSkill, removeInstructions of text on lines of its own, revoke of an act grant) are what undo sends, and stay open after a version that no longer suggests what they take away. Every change that widens the agent must be in the suggestion of the add-on installed now: a later version that suggests more applies nothing by itself. The request names the revision of the agent the caller read; an agent changed since is refused with 409 agent_changed. The answer lists the changes that took effect and the request that undoes them (undo), and reconfirm when the agent works for the add-on and gained an act grant: its runs hold it only after the delegation is saved again. The write needs the person's own browser session (same-origin fetch with X-LocalAI-Confirm equal to the add-on ID): an API key, a bearer token, an MCP session, an add-on page or a tool call is refused with 403 not_human_surface.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param id path string true "Add-on ID"
// @Param setup body AgentSetupRequest true "The agent, its revision and the changes"
// @Success 200 {object} AgentSetupResult "The changes that took effect and how to undo them"
// @Failure 400 {object} AddonErrorResponse "A change the add-on does not suggest, or that cannot be applied"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "No such add-on or agent"
// @Failure 409 {object} AddonErrorResponse "agent_changed: the agent changed since the caller read it"
// @Failure 503 {object} AddonErrorResponse "The add-on owner or the agents are unavailable"
// @Router /api/addons/{id}/agent-setup [post]
func PostAgentSetup(deps AgentSetupDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		owner, id, a, asks, ok := agentSetupCall(c, deps, db, s)
		if !ok {
			return nil
		}
		if !humanSurface(c, s, a, id) {
			return c.JSON(403, AddonErrorResponse{Error: AddonError{Type: gateway.HostGrantsNotHumanSurface, Code: 403, Message: "This action requires your own browser session"}})
		}
		var req AgentSetupRequest
		if err := decode(c, &req); err != nil || req.Agent == "" || req.Revision == "" {
			return failure(c, 400, "An agent, its revision and the changes are expected")
		}
		if refusal := checkSetupChanges(id, asks.Delegation, req.Changes); refusal != "" {
			return failure(c, 400, refusal)
		}
		ctx := c.Request().Context()
		got, err := deps.Apply(ctx, owner, req.Agent, req.Revision, req.Changes)
		switch {
		case errors.Is(err, ErrNoAgent):
			return failure(c, 404, "That is not one of your agents")
		case errors.Is(err, ErrSetupConflict):
			return c.JSON(409, AddonErrorResponse{Error: AddonError{Type: "agent_changed", Code: 409, Message: "The agent changed since you read it"}})
		case errors.Is(err, ErrSetupRefused):
			return failure(c, 400, "That change cannot be applied to this agent")
		case err != nil:
			return failure(c, 503, "Agents unavailable")
		}
		out := AgentSetupResult{Agent: req.Agent, Revision: got.Revision, Applied: got.Applied,
			Undo: AgentSetupUndo{Agent: req.Agent, Revision: got.Revision, Changes: got.Undo}}
		if out.Applied == nil {
			out.Applied = []AgentSetupChange{}
		}
		if out.Undo.Changes == nil {
			out.Undo.Changes = []AgentSetupChange{}
		}
		sug := suggestionView(asks.Delegation)
		out.Has = AgentSetupHas{Addon: slices.Contains(got.Addons, id), Skills: []string{}, Acts: slices.Clone(got.Acts)}
		if out.Has.Acts == nil {
			out.Has.Acts = []string{}
		}
		if sug != nil {
			for _, sk := range sug.Skills {
				if slices.Contains(got.Skills, sk) {
					out.Has.Skills = append(out.Has.Skills, sk)
				}
			}
			out.Has.Instructions = sug.Instructions != "" && containsText(got.Instructions, sug.Instructions)
		}
		if d, _, err := deps.Store.Get(ctx, owner, id); err == nil && d.ID != "" {
			if da, ok := d.AgentByID(req.Agent); ok {
				out.Reconfirm = slices.ContainsFunc(got.Acts, func(g string) bool { return !slices.Contains(da.Acts, g) })
			}
		}
		return c.JSON(200, out)
	}
}

// containsText says whether the instructions contain the text, ignoring the
// space around it.
func containsText(instructions, text string) bool {
	text = strings.TrimSpace(text)
	return text != "" && strings.Contains(instructions, text)
}
