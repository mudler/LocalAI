// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The setup of an add-on with a person's saved agents. An add-on suggests in
// its manifest (capabilities.delegation.agentSetup) what an agent that works
// for it needs: the add-on itself, some of its skills, text for the agent's
// instructions and act grants. The person reads where each agent stands and
// applies the changes they tick, all at once, to one of their own agents. The
// caller (the route) bounds the changes by the suggestion and makes sure that
// the person, not the add-on, asked; this file reads and writes the agent.

// AgentSetupOp is one kind of change to an agent.
type AgentSetupOp string

// The changes. The first four widen the agent; the others narrow it and are
// what an undo sends.
const (
	SetupAddAddon           AgentSetupOp = "addAddon"
	SetupAddSkill           AgentSetupOp = "addSkill"
	SetupAppendInstructions AgentSetupOp = "appendInstructions"
	SetupGrant              AgentSetupOp = "grant"
	SetupRemoveAddon        AgentSetupOp = "removeAddon"
	SetupRemoveSkill        AgentSetupOp = "removeSkill"
	SetupRemoveInstructions AgentSetupOp = "removeInstructions"
	SetupRevoke             AgentSetupOp = "revoke"
)

// AgentSetupChange is one change: Value is the add-on ID, the skill name, the
// text or the grant, by Op.
type AgentSetupChange struct {
	Op    AgentSetupOp `json:"op"`
	Value string       `json:"value"`
}

// Errors of the agent setup.
var (
	// ErrAgentChanged means the agent is no longer at the revision the person
	// read: somebody edited it meanwhile. Nothing is applied.
	ErrAgentChanged = errors.New("studio: the agent changed since it was read")
	// ErrSetupInvalid means a change cannot be applied as asked.
	ErrSetupInvalid = errors.New("studio: invalid agent setup change")
)

// MaxSetupChanges bounds the changes of one apply.
const MaxSetupChanges = 32

// AgentSetupHas is what an agent already has of a suggestion.
type AgentSetupHas struct {
	Addon        bool     `json:"addon"`
	Skills       []string `json:"skills"`
	Instructions bool     `json:"instructions"`
	Acts         []string `json:"acts"`
}

// AgentSetupUses is where an agent is used: in how many of the person's
// newest chats (ChatsMore says that there may be more than were counted) and
// in how many automations.
type AgentSetupUses struct {
	Chats       int  `json:"chats"`
	ChatsMore   bool `json:"chatsMore,omitempty"`
	Automations int  `json:"automations"`
}

// AgentSetupState is one of the person's own agents against a suggestion.
type AgentSetupState struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision string `json:"revision"`
	// Project is set for an agent of a project: the project may cap what the
	// agent keeps.
	Project bool           `json:"project,omitempty"`
	Has     AgentSetupHas  `json:"has"`
	Uses    AgentSetupUses `json:"uses"`
}

// AgentSetupWant is what the states are compared with: the add-on, its
// suggested skills and instructions.
type AgentSetupWant struct {
	AddonID      string
	Skills       []string
	Instructions string
}

// AgentRevision is the revision of an agent that an apply must name.
func AgentRevision(a agents.Agent) string { return a.Updated.UTC().Format(time.RFC3339Nano) }

// maxSetupChatScan is how many of the person's newest chats are counted.
const maxSetupChatScan = 2000

// AgentSetupStates lists the user's own agents with what each has of the
// suggestion and where it is used. Agents shared with the user are not listed:
// the user cannot change them.
func (s *Service) AgentSetupStates(ctx context.Context, user string, want AgentSetupWant) ([]AgentSetupState, error) {
	list, err := s.Agents(ctx, user)
	if err != nil {
		return nil, err
	}
	chats, more := s.chatsByAgent(ctx, user)
	out := make([]AgentSetupState, 0, len(list))
	for _, a := range list {
		st := AgentSetupState{ID: a.ID, Name: a.Name, Revision: AgentRevision(a), Project: a.ProjectID != "", Has: setupHas(a, want),
			Uses: AgentSetupUses{Chats: chats[a.ID], ChatsMore: more}}
		if autos, err := s.AgentAutomations(ctx, user, a.ID); err == nil {
			st.Uses.Automations = len(autos)
		}
		out = append(out, st)
	}
	return out, nil
}

func setupHas(a agents.Agent, want AgentSetupWant) AgentSetupHas {
	h := AgentSetupHas{Addon: slices.Contains(a.Addons, want.AddonID), Skills: []string{}, Acts: []string{}}
	for _, sk := range want.Skills {
		if slices.Contains(a.Skills, sk) {
			h.Skills = append(h.Skills, sk)
		}
	}
	h.Instructions = want.Instructions != "" && strings.Contains(a.Instructions, strings.TrimSpace(want.Instructions))
	for _, g := range builtins.ActGrants() {
		if slices.Contains(a.Builtins, g) {
			h.Acts = append(h.Acts, g)
		}
	}
	return h
}

// chatsByAgent counts the user's newest chats by agent (sub-agents left out).
// more says that the scan stopped before the oldest chat.
func (s *Service) chatsByAgent(ctx context.Context, user string) (map[string]int, bool) {
	out := map[string]int{}
	if s.d.Store == nil {
		return out, false
	}
	p := principal(user)
	var cursor session.ChatCursor
	for seen := 0; seen < maxSetupChatScan; {
		page, err := s.d.Store.ListChats(ctx, p, cursor, 200)
		if err != nil {
			return out, true
		}
		for _, rec := range page {
			if rec.AgentID != "" && rec.Kind != session.KindSubAgent {
				out[rec.AgentID]++
			}
		}
		seen += len(page)
		if len(page) < 200 {
			return out, false
		}
		last := page[len(page)-1]
		cursor = session.ChatCursor{Updated: last.Updated, ID: last.ID}
	}
	return out, true
}

// AgentSetupResult is the agent after an apply: the changes that took
// effect, in order, and the changes that undo them.
type AgentSetupResult struct {
	Agent    agents.Agent
	Applied  []AgentSetupChange
	Undo     []AgentSetupChange
	Revision string
}

// ApplyAgentSetup applies the changes to one of the user's own agents in one
// save, when the agent is still at revision. A change that is already in
// place is left out of Applied. A project may cap what the agent keeps; what
// it dropped is left out too. The caller has bounded the changes.
func (s *Service) ApplyAgentSetup(ctx context.Context, user, agentID, revision string, changes []AgentSetupChange) (AgentSetupResult, error) {
	if s.d.Agents == nil {
		return AgentSetupResult{}, ErrAgentsOff
	}
	if len(changes) == 0 || len(changes) > MaxSetupChanges {
		return AgentSetupResult{}, fmt.Errorf("%w: 1 to %d changes", ErrSetupInvalid, MaxSetupChanges)
	}
	// Two applies of the same agent on this process take turns, so the
	// second sees the revision of the first and is refused. The check is not
	// a compare-and-swap in the store: a save of the agent elsewhere (its own
	// page, another frontend) between the read and the write is still the
	// last to win, as for any two saves of an agent.
	unlock := lockAgentSetup(principal(user), agentID)
	defer unlock()
	// Only the user's own agent: a shared one reads as missing.
	old, err := s.d.Agents.Get(ctx, principal(user), agentID)
	if err != nil {
		return AgentSetupResult{}, err
	}
	if AgentRevision(old) != revision {
		return AgentSetupResult{}, ErrAgentChanged
	}
	// The lists that change are copied: the store's copy stays as it was
	// read, to tell what took effect.
	a := old
	a.Addons, a.Skills, a.Builtins = slices.Clone(old.Addons), slices.Clone(old.Skills), slices.Clone(old.Builtins)
	for _, ch := range changes {
		if err := applySetupChange(&a, ch); err != nil {
			return AgentSetupResult{}, err
		}
	}
	// The lists are always sent, so the save writes exactly them.
	if a.Builtins == nil {
		a.Builtins = []string{}
	}
	saved, err := s.SaveAgent(ctx, user, a)
	if err != nil {
		return AgentSetupResult{}, err
	}
	res := AgentSetupResult{Agent: saved, Revision: AgentRevision(saved), Applied: []AgentSetupChange{}, Undo: []AgentSetupChange{}}
	for _, ch := range changes {
		if undo, ok := setupTookEffect(old, saved, ch); ok {
			res.Applied = append(res.Applied, ch)
			res.Undo = append(res.Undo, undo)
		}
	}
	slices.Reverse(res.Undo)
	return res, nil
}

// wholeLines finds the last place where text stands on lines of its own in
// instructions, or -1. A removal takes whole lines only, such as a paragraph
// that an apply added, never a part of the person's own sentence.
func wholeLines(instructions, text string) int {
	end := len(instructions)
	for {
		i := strings.LastIndex(instructions[:end], text)
		if i < 0 || text == "" {
			return -1
		}
		j := i + len(text)
		if (i == 0 || instructions[i-1] == '\n') && (j == len(instructions) || instructions[j] == '\n') {
			return i
		}
		end = i + len(text) - 1
	}
}

// agentSetupLocks hold one lock per agent being set up on this process.
var agentSetupLocks sync.Map // owner + "\x00" + agent -> *sync.Mutex

func lockAgentSetup(owner, agentID string) func() {
	m, _ := agentSetupLocks.LoadOrStore(owner+"\x00"+agentID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// instructionsSep separates appended text from the instructions before it.
const instructionsSep = "\n\n"

func applySetupChange(a *agents.Agent, ch AgentSetupChange) error {
	v := ch.Value
	if v == "" {
		return fmt.Errorf("%w: %s needs a value", ErrSetupInvalid, ch.Op)
	}
	switch ch.Op {
	case SetupAddAddon:
		if !slices.Contains(a.Addons, v) {
			a.Addons = append(a.Addons, v)
		}
	case SetupRemoveAddon:
		a.Addons = slices.DeleteFunc(a.Addons, func(x string) bool { return x == v })
	case SetupAddSkill:
		if !slices.Contains(a.Skills, v) {
			a.Skills = append(a.Skills, v)
		}
	case SetupRemoveSkill:
		a.Skills = slices.DeleteFunc(a.Skills, func(x string) bool { return x == v })
	case SetupGrant, SetupRevoke:
		if !slices.Contains(builtins.ActGrants(), v) {
			return fmt.Errorf("%w: %q is not an act grant", ErrSetupInvalid, v)
		}
		if ch.Op == SetupGrant {
			if !slices.Contains(a.Builtins, v) {
				a.Builtins = append(a.Builtins, v)
			}
		} else {
			a.Builtins = slices.DeleteFunc(a.Builtins, func(x string) bool { return x == v })
		}
	case SetupAppendInstructions:
		text := strings.TrimSpace(v)
		if !contract.LinedText(text, contract.MaxSetupInstructions) {
			return fmt.Errorf("%w: the instructions are 1 to %d characters without control or format characters", ErrSetupInvalid, contract.MaxSetupInstructions)
		}
		if strings.Contains(a.Instructions, text) {
			return nil
		}
		if strings.TrimSpace(a.Instructions) == "" {
			a.Instructions = text
		} else {
			a.Instructions = strings.TrimRight(a.Instructions, "\n ") + instructionsSep + text
		}
	case SetupRemoveInstructions:
		text := strings.TrimSpace(v)
		i := wholeLines(a.Instructions, text)
		if text == "" || i < 0 {
			return nil
		}
		before := strings.TrimRight(a.Instructions[:i], "\n ")
		after := strings.TrimLeft(a.Instructions[i+len(text):], "\n ")
		switch {
		case before == "":
			a.Instructions = after
		case after == "":
			a.Instructions = before
		default:
			a.Instructions = before + instructionsSep + after
		}
	default:
		return fmt.Errorf("%w: unknown change %q", ErrSetupInvalid, ch.Op)
	}
	return nil
}

// setupTookEffect says whether the change is in saved and was not in old, and
// the change that undoes it.
func setupTookEffect(old, saved agents.Agent, ch AgentSetupChange) (AgentSetupChange, bool) {
	v := ch.Value
	in := func(list []string) bool { return slices.Contains(list, v) }
	switch ch.Op {
	case SetupAddAddon:
		return AgentSetupChange{Op: SetupRemoveAddon, Value: v}, !in(old.Addons) && in(saved.Addons)
	case SetupRemoveAddon:
		return AgentSetupChange{Op: SetupAddAddon, Value: v}, in(old.Addons) && !in(saved.Addons)
	case SetupAddSkill:
		return AgentSetupChange{Op: SetupRemoveSkill, Value: v}, !in(old.Skills) && in(saved.Skills)
	case SetupRemoveSkill:
		return AgentSetupChange{Op: SetupAddSkill, Value: v}, in(old.Skills) && !in(saved.Skills)
	case SetupGrant:
		return AgentSetupChange{Op: SetupRevoke, Value: v}, !in(old.Builtins) && in(saved.Builtins)
	case SetupRevoke:
		return AgentSetupChange{Op: SetupGrant, Value: v}, in(old.Builtins) && !in(saved.Builtins)
	case SetupAppendInstructions:
		text := strings.TrimSpace(v)
		return AgentSetupChange{Op: SetupRemoveInstructions, Value: text}, !strings.Contains(old.Instructions, text) && strings.Contains(saved.Instructions, text)
	case SetupRemoveInstructions:
		text := strings.TrimSpace(v)
		return AgentSetupChange{Op: SetupAppendInstructions, Value: text}, strings.Contains(old.Instructions, text) && old.Instructions != saved.Instructions
	}
	return AgentSetupChange{}, false
}
