package builtins

import (
	"regexp"
	"slices"
	"strings"
)

// The action policy of an unattended run: a trigger or an agent job, which
// runs with no person at the screen. A run like that starts read only. It may
// do more only for the classes of action that the owner granted (the act.*
// grants), and a run that the owner fixed as read only may do nothing but
// read, whatever it was granted.
//
// The policy is a pure function of the tool being called and the run's
// rights, so every tool of every source goes through the same table and the
// answer does not depend on the prompt.

// The action classes. A tool that only reads has none.
const (
	// ClassFiles is a write inside the fence of the run's folders.
	ClassFiles = GrantActFiles
	// ClassAddons is an action tool of an add-on (any kind but read).
	ClassAddons = GrantActAddons
	// ClassSend is a message beyond the delivery target of the run.
	ClassSend = GrantActSend
	// ClassSpend is a paid or external tool: the network, an MCP server, or an
	// add-on tool that acts with the person's credential outside LocalAI.
	ClassSpend = GrantActSpend
)

// addonGrantRE is the shape of a grant of one add-on: act.addons:<id>.
var addonGrantRE = regexp.MustCompile(`^act\.addons:[a-z0-9][a-z0-9._-]{0,63}$`)

// ActGrants lists the act.* names in declaration order.
func ActGrants() []string {
	return []string{ClassFiles, ClassAddons, ClassSend, ClassSpend}
}

// ValidActGrant says whether name is an act.* grant that a trigger may carry:
// one of the four classes, or act.addons:<id> for one add-on.
func ValidActGrant(name string) bool {
	return slices.Contains(ActGrants(), name) || addonGrantRE.MatchString(name)
}

// AddonActGrant is the grant that allows the action tools of one add-on.
func AddonActGrant(addonID string) string { return ClassAddons + ":" + addonID }

// ActTool is what the policy needs to know of a tool call.
type ActTool struct {
	// Name is the tool as the model sees it.
	Name string
	// Read is true for a tool that only reads. It is the add-on's declared
	// kind (contract.ToolKindRead) for an add-on tool.
	Read bool
	// Class is the class of an acting tool: one of the Class constants.
	Class string
	// AddonID names the add-on of an add-on tool, for act.addons:<id>.
	AddonID string
	// External is true for an acting tool that reaches outside LocalAI with a
	// credential or the network; it needs act.spend as well as its class.
	External bool
	// ArgsHash is the hash of the call's arguments (acts.Hash). A one-use
	// grant serves only the call whose hash it carries.
	ArgsHash string
}

// OnceGrant is the one-use permission a person gave for one call: the tool,
// the hash of its arguments and the grants it stands in for. The policy only
// reads it; whoever holds the store uses it up (acts.ChatState.Take).
type OnceGrant struct {
	// ID names the grant (the request that made it).
	ID       string
	Tool     string
	ArgsHash string
	Missing  []string
}

// ActPolicy is the rights of one unattended run.
type ActPolicy struct {
	// ReadOnly says that the owner fixed the run to read and report: the
	// binding that made it is in the auto_readonly mode, or the run declared
	// that it only reads. No grant overrides it.
	ReadOnly bool
	// Held are the act.* grants the run holds: what the owner gave the
	// trigger, within what the agent's grants allow.
	Held []string
	// Attended says that a person watches the run, so a refused call may ask
	// them (ActVerdict.Ask) instead of ending the run.
	Attended bool
	// Ceiling is what the person may grant to the run at all: the act.*
	// grants the server offers and the account has. A grant outside it is
	// never given, whatever the person clicked. Used only when Attended.
	Ceiling []string
	// Once are the live one-use grants of the chat.
	Once []OnceGrant
}

// ActVerdict is the answer of the policy.
type ActVerdict struct {
	Allowed bool
	// Missing is the first grant the run lacks. Empty when allowed, and for a
	// read only run.
	Missing string
	// Reason is a short code for the audit line: read, granted, read_only,
	// not_granted.
	Reason string
	// Sentence is what the model is told when the call is refused. It is a
	// plain sentence the model can pass on to the person.
	Sentence string
	// Missing lists every grant the call lacked (Missing is the first).
	MissingAll []string
	// Ask is true when a person watches and may grant what is missing: the
	// caller stores a request and waits for the answer.
	Ask bool
	// GrantID names the one-use grant that allowed the call (Reason once). The
	// caller must use it up before the call runs.
	GrantID string
}

// holds says whether the run holds need. act.addons:<id> is satisfied by
// act.addons too.
func (p ActPolicy) holds(need string) bool {
	if slices.Contains(p.Held, need) {
		return true
	}
	if id, ok := strings.CutPrefix(need, ClassAddons+":"); ok && id != "" {
		return slices.Contains(p.Held, ClassAddons)
	}
	return false
}

// Decide checks one tool call. A tool that reads is always allowed. Any other
// is refused unless the run is not read only and holds every grant the tool
// needs; a tool with no class is refused, never assumed harmless.
//
// A call that lacks grants is still allowed by a live one-use grant for this
// tool and these arguments, when the ceiling admits every grant it stands in
// for. A read only run never takes one. In an attended run a refusal that the
// ceiling would admit asks the person (Ask).
func (p ActPolicy) Decide(t ActTool) ActVerdict {
	if t.Read {
		return ActVerdict{Allowed: true, Reason: "read"}
	}
	if p.ReadOnly {
		return ActVerdict{Reason: "read_only", Sentence: "I did not run " + t.Name + ": this run was set up to read and report only, so it cannot " +
			"change anything. Say in your answer what you wanted to do, and leave it to the owner."}
	}
	var missing []string
	for _, n := range t.needs() {
		if !p.holds(n) {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return ActVerdict{Allowed: true, Reason: "granted"}
	}
	if p.Attended {
		return p.decideAttended(t, missing)
	}
	n := missing[0]
	return ActVerdict{Missing: n, MissingAll: missing, Reason: "not_granted", Sentence: "I did not run " + t.Name + ": nobody is here to approve it and this run " +
		"has no permission for " + n + ". Say in your answer what you wanted to do; the owner can allow " + n + " for this run."}
}

func (p ActPolicy) decideAttended(t ActTool, missing []string) ActVerdict {
	above := slices.ContainsFunc(missing, func(n string) bool { return !p.admits(n) })
	if !above {
		for _, g := range p.Once {
			if g.matches(t, missing) {
				return ActVerdict{Allowed: true, Reason: "once", GrantID: g.ID, MissingAll: missing}
			}
		}
	}
	v := ActVerdict{Missing: missing[0], MissingAll: missing}
	if above {
		v.Reason = "above_ceiling"
		v.Sentence = "I did not run " + t.Name + ": it needs permission for " + strings.Join(missing, ", ") + ", which this account or server " +
			"does not offer to this agent. Say in your answer what you wanted to do, and leave it to the owner."
		return v
	}
	v.Reason, v.Ask = "not_granted", true
	v.Sentence = "I did not run " + t.Name + ": it needs permission for " + strings.Join(missing, ", ") + ". I asked the owner; " +
		"they can approve it in the card in the chat. Say in your answer what you wanted to do."
	return v
}

// admits says whether the ceiling covers a grant: the name itself, or
// act.addons for act.addons:<id>.
func (p ActPolicy) admits(need string) bool {
	if slices.Contains(p.Ceiling, need) {
		return true
	}
	if id, ok := strings.CutPrefix(need, ClassAddons+":"); ok && id != "" {
		return slices.Contains(p.Ceiling, ClassAddons)
	}
	return false
}

// matches says whether the grant serves this call: the same tool and
// arguments, and every grant the call lacks is one the grant stands in for.
func (g OnceGrant) matches(t ActTool, missing []string) bool {
	if g.ID == "" || t.ArgsHash == "" || g.Tool != t.Name || g.ArgsHash != t.ArgsHash {
		return false
	}
	for _, n := range missing {
		if !slices.Contains(g.Missing, n) {
			return false
		}
	}
	return true
}

// needs lists the grants a tool call requires. A tool with an unknown class
// needs one nobody holds, so it is refused.
func (t ActTool) needs() []string {
	var out []string
	switch t.Class {
	case ClassAddons:
		if t.AddonID != "" {
			out = append(out, AddonActGrant(t.AddonID))
		} else {
			out = append(out, ClassAddons)
		}
	case ClassFiles, ClassSend, ClassSpend:
		out = append(out, t.Class)
	default:
		return []string{"act.unclassified"}
	}
	if t.External && t.Class != ClassSpend {
		out = append(out, ClassSpend)
	}
	return out
}
