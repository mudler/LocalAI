// SPDX-License-Identifier: MIT
package contract

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The setup of an add-on with a person's agent. An add-on that works through
// a saved agent of the person (agent.run, tool.call) or that messages them
// (connector.notify) says in its manifest what it needs:
//
//   - agentSetup: what it suggests to change in the agent: its skills, text to
//     add to the agent's instructions, and the act grants a run needs while
//     nobody watches, each with a reason. The host shows the suggestion; it
//     applies nothing until the person ticks each change and confirms it in
//     their own browser session. A new version that suggests more changes
//     nothing that was applied.
//   - agentRoles: the roles a delegated agent can fill ("does the work",
//     "checks the work"). The person assigns their agents; agent.run takes a
//     role in place of an agent ID.
//   - notifyPurposes: what its messages are for ("questions", "results"). The
//     person chooses one or more connections for each; connector.notify takes
//     a purpose and the host routes the message. An add-on with a reminder
//     source (see reminders.go) may declare them without connector.notify.
//
// The add-on declares; it never applies, ticks or reads what the person did
// not grant. Everything here is plain text that the add-on wrote: the host
// treats it as untrusted, shows it as the add-on's words and never runs it as
// an instruction of the person.

// AgentSetupFeatureLevel is the feature level of capabilities.delegation
// (agentSetup, agentRoles, notifyPurposes), NotifyRequest.Purpose,
// AgentRunRequest.AgentRole, DelegationView.Connections and
// DelegationAgentRef.Roles. A host older than it refuses the manifest field,
// and decodes the new request fields as unknown, so an add-on that uses them
// declares the level.
const AgentSetupFeatureLevel uint64 = 27

// RunToolsFeatureLevel is the feature level of
// capabilities.delegation.runTools.
const RunToolsFeatureLevel uint64 = 40

// RunToolsAgent is the value of DelegationCapability.RunTools with which the
// runs of a delegated agent get the agent's own tools, without those the
// person switched off.
const RunToolsAgent = "agent"

// RunsFollowAgent says whether the add-on declares runTools "agent".
func (d *DelegationCapability) RunsFollowAgent() bool {
	return d != nil && d.RunTools == RunToolsAgent
}

// Limits of capabilities.delegation.
const (
	MaxSetupSkills       = 8
	MaxSetupInstructions = 2000
	MaxSetupReason       = 200
	MaxAgentRoles        = 8
	MaxNotifyPurposes    = 8
	MaxDelegationTitle   = 60
	MaxDelegationText    = 200
)

// SetupActs are the act grants that an add-on may ask to be given to an agent
// for its unattended runs. Each widens what the agent may do on its own.
var SetupActs = []string{"act.files", "act.addons", "act.send", "act.spend"}

// delegationKey is the shape of a role or purpose ID.
var delegationKey = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidDelegationKey reports whether s has the shape of a role or purpose ID.
func ValidDelegationKey(s string) bool { return delegationKey.MatchString(s) }

// DelegationCapability is capabilities.delegation. Feature level 27.
type DelegationCapability struct {
	// AgentSetup is what the add-on suggests to change in an agent that works
	// for it.
	AgentSetup *AgentSetup `json:"agentSetup,omitempty"`
	// AgentRoles are the roles a delegated agent can fill. They need
	// agent.run among the host operations.
	AgentRoles []AgentRole `json:"agentRoles,omitempty"`
	// NotifyPurposes are what the add-on's messages are for. They need
	// connector.notify among the host operations, or an event with recipients
	// (the host then writes the messages).
	NotifyPurposes []NotifyPurpose `json:"notifyPurposes,omitempty"`
	// RunTools is RunToolsAgent when a person may let the runs have every
	// tool of the agent, also tools it gains later, without those they switch
	// off. Empty: a run has the tools the person ticked. It needs agent.run
	// among the host operations. Feature level 40.
	RunTools string `json:"runTools,omitempty"`
}

// Clone copies capabilities.delegation, so that a reader cannot change the
// manifest the host keeps. It is nil for a nil receiver.
func (d *DelegationCapability) Clone() *DelegationCapability {
	if d == nil {
		return nil
	}
	out := *d
	out.AgentRoles, out.NotifyPurposes = slices.Clone(d.AgentRoles), slices.Clone(d.NotifyPurposes)
	if d.AgentSetup != nil {
		setup := *d.AgentSetup
		setup.Skills, setup.Acts = slices.Clone(setup.Skills), slices.Clone(setup.Acts)
		out.AgentSetup = &setup
	}
	return &out
}

// AgentSetup is a suggestion of changes to an agent. Nothing in it is applied
// without the person.
type AgentSetup struct {
	// Skills are names of the add-on's own skills (skillDefinitions without
	// shadows) to add to the agent.
	Skills []string `json:"skills,omitempty"`
	// Instructions is text to add at the end of the agent's instructions. The
	// person sees it, may edit it, and adds it or not. Lines are allowed;
	// control and format characters are not, so nothing is hidden from the
	// person.
	Instructions *Localized `json:"instructions,omitempty"`
	// Acts are the act grants the add-on needs for runs while nobody watches,
	// each with the reason the person reads.
	Acts []SetupAct `json:"acts,omitempty"`
}

// SetupAct is one act grant that the add-on asks for, and why.
type SetupAct struct {
	Grant  string     `json:"grant"`
	Reason *Localized `json:"reason"`
}

// AgentRole is one role that a delegated agent can fill.
type AgentRole struct {
	ID          string     `json:"id"`
	Title       *Localized `json:"title"`
	Description *Localized `json:"description,omitempty"`
	// Required says that the add-on cannot work until an agent fills it.
	Required bool `json:"required,omitempty"`
}

// NotifyPurpose is one purpose of the add-on's messages.
type NotifyPurpose struct {
	ID          string     `json:"id"`
	Title       *Localized `json:"title"`
	Description *Localized `json:"description,omitempty"`
}

// RoleIDs lists the declared roles.
func (d *DelegationCapability) RoleIDs() []string {
	if d == nil {
		return nil
	}
	out := make([]string, 0, len(d.AgentRoles))
	for _, r := range d.AgentRoles {
		out = append(out, r.ID)
	}
	return out
}

// PurposeIDs lists the declared purposes.
func (d *DelegationCapability) PurposeIDs() []string {
	if d == nil {
		return nil
	}
	out := make([]string, 0, len(d.NotifyPurposes))
	for _, p := range d.NotifyPurposes {
		out = append(out, p.ID)
	}
	return out
}

// LinedText is text that hides nothing from the person who reads it: valid
// UTF-8, not blank, at most max characters, line breaks and tabs but no other
// control or format character, no line or paragraph separator, no character
// that draws nothing (variation selectors, the Hangul fillers, the
// private-use areas), and at most two line breaks in a row. A model reads
// every character, so nothing may be there that the person cannot see.
func LinedText(s string, max int) bool {
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || n == 0 || n > max || strings.TrimSpace(s) == "" {
		return false
	}
	if strings.Contains(s, "\n\n\n") {
		return false
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) ||
			unicode.Is(unicode.Co, r) || unicode.Is(unicode.Variation_Selector, r) || blankLetter(r) {
			return false
		}
	}
	return true
}

// blankLetter reports the letters that draw as white space.
func blankLetter(r rune) bool {
	switch r {
	case 0x115F, 0x1160, 0x3164, 0xFFA0, 0x2800, 0x180E:
		return true
	}
	return false
}

// validSetupText is Localized.valid for text with lines.
func (l Localized) validSetupText(max int) bool {
	if l.ByLanguage == nil {
		return LinedText(l.Text, max)
	}
	if l.Text != "" || len(l.ByLanguage) == 0 || len(l.ByLanguage) > MaxLanguages {
		return false
	}
	seen := map[string]bool{}
	for tag, text := range l.ByLanguage {
		key := strings.ToLower(tag)
		if len(tag) > 35 || !languageTag.MatchString(tag) || seen[key] || !LinedText(text, max) {
			return false
		}
		seen[key] = true
	}
	return true
}

func hostOp(c Capabilities, op string) bool {
	h := c.HostOperations
	return h != nil && (slices.Contains(h.Required, op) || slices.Contains(h.Optional, op))
}

// validateDelegation checks capabilities.delegation.
func validateDelegation(c Capabilities) error {
	d := c.Delegation
	if d == nil {
		return nil
	}
	if d.AgentSetup == nil && len(d.AgentRoles) == 0 && len(d.NotifyPurposes) == 0 && d.RunTools == "" {
		return fmt.Errorf("delegation: declare agentSetup, agentRoles, notifyPurposes or runTools")
	}
	if d.RunTools != "" {
		if d.RunTools != RunToolsAgent {
			return fmt.Errorf("delegation.runTools: the only value is %q", RunToolsAgent)
		}
		if !hostOp(c, AgentRunOp) {
			return fmt.Errorf("delegation.runTools: needs the host operation %s", AgentRunOp)
		}
	}
	if s := d.AgentSetup; s != nil {
		if len(s.Skills) == 0 && s.Instructions == nil && len(s.Acts) == 0 {
			return fmt.Errorf("delegation.agentSetup: suggest skills, instructions or acts")
		}
		if len(s.Skills) > MaxSetupSkills || !uniqueIDs(s.Skills) {
			return fmt.Errorf("delegation.agentSetup.skills: at most %d, each once", MaxSetupSkills)
		}
		for _, name := range s.Skills {
			if !slices.ContainsFunc(c.SkillDefinitions, func(sd SkillDefinition) bool { return sd.Name == name && sd.Shadows == "" }) {
				return fmt.Errorf("delegation.agentSetup.skills: %q is not a skill of the add-on", name)
			}
		}
		if s.Instructions != nil && !s.Instructions.validSetupText(MaxSetupInstructions) {
			return fmt.Errorf("delegation.agentSetup.instructions: 1 to %d characters of text without control or format characters", MaxSetupInstructions)
		}
		var grants []string
		for _, a := range s.Acts {
			if !slices.Contains(SetupActs, a.Grant) || slices.Contains(grants, a.Grant) {
				return fmt.Errorf("delegation.agentSetup.acts: each grant is one of %s, once", strings.Join(SetupActs, ", "))
			}
			grants = append(grants, a.Grant)
			if a.Reason == nil || !a.Reason.valid(MaxSetupReason) {
				return fmt.Errorf("delegation.agentSetup.acts: %s needs a reason of 1 to %d characters", a.Grant, MaxSetupReason)
			}
		}
	}
	if len(d.AgentRoles) > 0 {
		if !hostOp(c, AgentRunOp) {
			return fmt.Errorf("delegation.agentRoles: needs the host operation %s", AgentRunOp)
		}
		if len(d.AgentRoles) > MaxAgentRoles {
			return fmt.Errorf("delegation.agentRoles: at most %d", MaxAgentRoles)
		}
		if err := validateKeyed("agentRoles", d.RoleIDs(), func(i int) (*Localized, *Localized) {
			return d.AgentRoles[i].Title, d.AgentRoles[i].Description
		}); err != nil {
			return err
		}
	}
	if len(d.NotifyPurposes) > 0 {
		if !hostOp(c, ConnectorNotifyOp) && !c.HasReminderSources() {
			return fmt.Errorf("delegation.notifyPurposes: needs the host operation %s or an event with recipients", ConnectorNotifyOp)
		}
		if len(d.NotifyPurposes) > MaxNotifyPurposes {
			return fmt.Errorf("delegation.notifyPurposes: at most %d", MaxNotifyPurposes)
		}
		if err := validateKeyed("notifyPurposes", d.PurposeIDs(), func(i int) (*Localized, *Localized) {
			return d.NotifyPurposes[i].Title, d.NotifyPurposes[i].Description
		}); err != nil {
			return err
		}
	}
	return nil
}

func validateKeyed(field string, ids []string, text func(int) (*Localized, *Localized)) error {
	seen := map[string]bool{}
	for i, id := range ids {
		if !ValidDelegationKey(id) || seen[id] {
			return fmt.Errorf("delegation.%s: each id is 1 to 32 lower-case letters, digits or dashes, starting with a letter, once", field)
		}
		seen[id] = true
		title, desc := text(i)
		if title == nil || !title.valid(MaxDelegationTitle) {
			return fmt.Errorf("delegation.%s: %s needs a title of 1 to %d characters", field, id, MaxDelegationTitle)
		}
		if desc != nil && !desc.valid(MaxDelegationText) {
			return fmt.Errorf("delegation.%s: the description of %s is 1 to %d characters", field, id, MaxDelegationText)
		}
	}
	return nil
}
