package studio

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// This file is the enforcement of the permission model of connectors (see
// contract.ConnectorCapabilityNames). One pure function, Authorize, decides
// whether a sender may use a capability. The connector manager runs it for the
// sender of each message and hands the outcome to the turn (turnGrant), where
// the tool builder offers a gated tool only for a capability the sender holds
// and the tool itself checks again when the model calls it.

// AccessSubject is what the host knows of the sender of a message. Roles are
// the IDs that the kind declares (Ingest dropped the others); nothing here is
// a name or text that the sender wrote.
type AccessSubject struct {
	SenderID string
	Roles    []string
	// Allowlisted says the message was let in: the sender is listed, or the
	// chat is (a listed group), or the binding accepts anyone.
	Allowlisted bool
	// Listed says the sender itself is on the allowlist, by ID or by handle.
	// A match through a channel or group entry, or a binding that accepts
	// anyone, does not set it: those let a whole room talk to the bot, and the
	// trust of a listed sender must not reach the rest of the room.
	Listed bool
	// ViaChannel says the message was let in because its chat is an entry of
	// the allowlist. ChannelActs says that entry has the level TrustAct (see
	// connectors.Binding.AllowTrust): every member of the chat then holds the
	// capabilities that are not sensitive, as a listed sender does. Neither is
	// set for a direct message, so a member who is not listed gets nothing from
	// the entry of a channel when they write in private.
	ViaChannel, ChannelActs bool
}

// Decision is the outcome of Authorize for one capability.
type Decision struct {
	Capability string `json:"capability"`
	Allowed    bool   `json:"allowed"`
	// Via says how the sender got the capability: "paired", "allowlist" (a
	// sender on the allowlist, for a capability that is not sensitive) or
	// "role:<id>".
	Via string `json:"via,omitempty"`
	// Reason says why the capability was refused. It is safe to show to the
	// sender and to the model.
	Reason string `json:"reason,omitempty"`
	// The fields below describe the first link of the chain that refused (see
	// connectorreasons.go). They are empty for an allowed capability.
	//
	// Code is one of the Code constants; BlockedBy is the link (server,
	// tools, agent, connection or sender); Message is one plain sentence for
	// the owner; Fix points at the one place that solves it; ThenCheck lists
	// the links after it that were not looked at.
	Code      string   `json:"code,omitempty"`
	BlockedBy string   `json:"blocked_by,omitempty"`
	Message   string   `json:"message,omitempty"`
	Fix       *Fix     `json:"fix,omitempty"`
	ThenCheck []string `json:"then_check,omitempty"`
	// Unknown says that the permission view cannot stand behind a refusal: it
	// could not read what the answer depends on, or the answer differs between
	// the people of this kind. Only the view sets it, with Allowed false.
	Unknown bool `json:"unknown,omitempty"`
}

// Authorize decides whether the sender may use a capability on a binding. The
// default is no. The links are checked in this order, and the first that
// fails is the answer:
//
//   - the binding must have an agent and the capability must be on the closed
//     list;
//   - off: a switch that is off now (the server, the Tools switch of the
//     agent, the grants of the agent);
//   - the capability must be in the ceiling of the binding (Caps);
//   - the sender must be allowed to talk to the bot, and then
//   - a sensitive capability needs a pairing that has not ended; neither a
//     role nor the allowlist counts;
//   - any other capability is held by a pairing, by a sender who is on the
//     allowlist themselves (Listed: their ID or handle is an entry), by a
//     chat that the owner set to let everyone in it act (ChannelActs; a
//     channel entry set to answer only does not count), or by a role of the sender that
//     the owner granted the capability (Grants) and that the kind can grant
//     (Permissions).
//
// kind is nil when the kind is not running: a role then counts for nothing.
// off is the verdict of the switches (see Connectors.offReason); the zero
// value means none is off. Authorize reads nothing else and writes nothing,
// so the whole matrix can be tested.
func Authorize(b connectors.Binding, kind *contract.ConnectorKind, s AccessSubject, capability string, now time.Time, off Block) Decision {
	deny := func(code, format string, a ...any) Decision {
		return refusal(b, capability, code, fmt.Sprintf(format, a...), nil)
	}
	switch {
	case b.CredentialsOnly():
		return deny(CodeNoAgent, "this connection has no agent: it holds credentials only")
	case !contract.KnownCapability(capability):
		d := deny(CodeUnknownCapability, "%q is not a capability", capability)
		d.ThenCheck = nil
		return d
	case off.Off():
		code := off.Code
		if code == "" {
			code = CodeServerSettingOff
		}
		return refusal(b, capability, code, off.Reason, off.Fix)
	case !slices.Contains(b.Caps, capability):
		return deny(CodeConnectionPermissionOff, "the owner has not enabled %s for this bot", capability)
	case !s.Allowlisted:
		return deny(CodeSenderNotListed, "the sender is not a listed person")
	}
	if s.SenderID != "" && b.IsPaired(s.SenderID, now) {
		return Decision{Capability: capability, Allowed: true, Via: "paired"}
	}
	if contract.SensitiveCapability(capability) {
		return deny(CodeSenderNeedsPairing, "%s needs a verified person: a sender that the owner verified with this bot", capability)
	}
	if s.Listed && s.SenderID != "" {
		return Decision{Capability: capability, Allowed: true, Via: "allowlist"}
	}
	if s.ChannelActs && s.SenderID != "" {
		return Decision{Capability: capability, Allowed: true, Via: ViaChannel}
	}
	if kind != nil && kind.Grantable(capability) {
		for _, id := range kind.FilterRoles(s.Roles) {
			for _, g := range b.Grants {
				if g.Role == id && slices.Contains(g.Caps, capability) {
					return Decision{Capability: capability, Allowed: true, Via: "role:" + id}
				}
			}
		}
	}
	reason := fmt.Sprintf("%s needs a listed person, or a verified person: one that the owner verified with this bot", capability)
	switch {
	case len(s.Roles) > 0 && kind == nil:
		return refusal(b, capability, CodeKindNotRunning, reason, nil)
	case len(s.Roles) > 0:
		return refusal(b, capability, CodeRoleNotGranted, reason, nil)
	}
	return refusal(b, capability, CodeChannelNotTrusted, untrustedReason(capability, s), nil)
}

// ViaChannel is the Via of a capability that a sender holds because the chat
// they write in is set to let everyone in it act.
const ViaChannel = "channel"

// untrustedReason is the English line of the log for a sender who is let in
// but not trusted. It names the sender and the way they were let in, and the
// two fixes, so the owner does not have to guess.
func untrustedReason(capability string, s AccessSubject) string {
	who := "the sender"
	if s.SenderID != "" {
		who = "sender " + s.SenderID
	}
	how := "because the bot accepts anyone"
	fix := "list the sender as a person, or use a verified person"
	if s.ViaChannel {
		how = "through a channel set to Answer only"
		fix = "list " + strings.TrimPrefix(who, "sender ") + " as a person, or set the channel to Let everyone here ask for actions"
		if s.SenderID == "" {
			fix = "list the sender as a person, or set the channel to Let everyone here ask for actions"
		}
	}
	return fmt.Sprintf("%s needs a trusted sender: %s was let in only %s; %s", capability, who, how, fix)
}

// ViaAgentConnection is the Via of a write that the connection of the agent
// allows without a tick of the messaging connection (see AuthorizeConnected).
const ViaAgentConnection = "agent-connection"

// ViaOwnData is the Via of a write that the tick of tools.write opens to every
// sender the bot lets in, on an add-on that keeps the owner's own data (see
// everyoneWrite).
const ViaOwnData = "own-data"

// AgentConnection is a connection that the agent itself selected for an
// add-on it lists, with the write mode of that connection.
type AgentConnection struct {
	Addon, Name, WriteMode string
}

// impliedWrite says whether the sender is one for whom connecting the agent to
// a connection already means that the agent may change things with it: the
// owner or a paired sender, let in, on a binding whose ceiling has no tools.write
// that the owner did not take away. It checks no connection and no mode; the
// off switches still decide first. Roles, listed senders, anyone-mode senders,
// triggers and sub-agents never pass: they have no pairing here.
func impliedWrite(b connectors.Binding, s AccessSubject, now time.Time, off Block) bool {
	return !b.CredentialsOnly() && !off.Off() && !b.WriteTickRemoved && !slices.Contains(b.Caps, contract.CapToolsWrite) &&
		s.Allowlisted && s.SenderID != "" && b.IsPaired(s.SenderID, now)
}

// everyoneWrite says whether the owner opened the write tools of the add-ons
// that keep the owner's own data to every sender the bot lets in: tools.write
// is in the ceiling, no switch is off, and the sender has an ID. Authorize
// stops short of this for a sender who is only let in (a bot that accepts
// anyone, a channel), and that stays so for every other tool; the data of
// these add-ons is the owner's, so the owner's tick decides for the whole bot.
func everyoneWrite(b connectors.Binding, s AccessSubject, off Block) bool {
	return !b.CredentialsOnly() && !off.Off() && slices.Contains(b.Caps, contract.CapToolsWrite) &&
		s.Allowlisted && s.SenderID != ""
}

// addonGate is the rule by which a turn with grant g passes for a tool of an
// add-on that needs capability. The gate of a turn (gateAddonToolFor) and the
// permission view use it, so they cannot differ. connected says that a sender
// who holds tools.write only by the connection of the agent passes (see
// writeConnected), and ownData that the add-on keeps the owner's own data. via
// names the rule that passes a sender who does not hold the capability itself.
func addonGate(g turnGrant, capability string, connected, ownData bool) (ok bool, via string) {
	switch {
	case slices.Contains(g.Caps, capability):
		return true, ""
	case capability != contract.CapToolsWrite:
		return false, ""
	case ownData && g.EveryoneWrite:
		return true, ViaOwnData
	case connected && g.ImpliedWrite:
		return true, ViaAgentConnection
	}
	return false, ""
}

// writeConnected is the connected argument of addonGate for a write tool of an
// add-on. An add-on with credentials needs a connection that the agent selected
// and that is not in write mode off (byAgent). An add-on that only keeps the
// owner's own data needs none: the agent was given the add-on.
func writeConnected(credentialed, ownData bool, byAgent func() bool) bool {
	if credentialed {
		return byAgent()
	}
	return ownData
}

// writeModeOn lists the connections whose write mode lets a call run or wait
// for a confirmation. The mode and the approval still decide which of the two.
func writeModeOn(conns []AgentConnection) []AgentConnection {
	return slices.DeleteFunc(slices.Clone(conns), func(c AgentConnection) bool { return c.WriteMode == "" || c.WriteMode == connectors.WriteOff })
}

// AuthorizeConnected is Authorize for the write tools of an add-on that the
// agent is connected to. It answers like Authorize, except that tools.write
// needs no tick in the ceiling when the sender is the owner or a paired sender
// and at least one connection the agent selected for the add-on is not in write
// mode off. conns are the connections of that add-on the agent selected (empty
// when the agent does not list the add-on or has none). The write mode and the
// approval keep deciding whether a call runs or waits: nothing here runs it.
func AuthorizeConnected(b connectors.Binding, kind *contract.ConnectorKind, s AccessSubject, now time.Time, off Block, conns []AgentConnection) Decision {
	d := Authorize(b, kind, s, contract.CapToolsWrite, now, off)
	if d.Allowed || !impliedWrite(b, s, now, off) || len(writeModeOn(conns)) == 0 {
		return d
	}
	return Decision{Capability: contract.CapToolsWrite, Allowed: true, Via: ViaAgentConnection}
}

// refusal builds the Decision of a refused capability from its code: who holds
// the link, the sentence for the owner, the fix and the links not looked at.
// reason is the English sentence of the log. fix, when nil, is the usual one
// for the code.
func refusal(b connectors.Binding, capability, code, reason string, fix *Fix) Decision {
	row := blockTable[code]
	if fix == nil {
		fix = defaultFix(b, capability, code)
	}
	return Decision{Capability: capability, Reason: reason, Code: code, BlockedBy: row.By,
		Message: blockMessage(code, capability), Fix: fix, ThenCheck: thenCheck(row.By, capability)}
}

// defaultFix is the fix of the links that Authorize itself checks. The
// switches name their own.
func defaultFix(b connectors.Binding, capability, code string) *Fix {
	switch code {
	case CodeNoAgent:
		return &Fix{Kind: FixOpenConnection, Target: "agent_id"}
	case CodeConnectionPermissionOff:
		return &Fix{Kind: FixOpenConnection, Target: "caps", Field: capability}
	case CodeSenderNotListed, CodeChannelNotTrusted:
		return &Fix{Kind: FixAddPerson, Target: "allow"}
	case CodeSenderNeedsPairing:
		return &Fix{Kind: FixPairSender, Target: "pairing"}
	case CodeRoleNotGranted:
		return &Fix{Kind: FixOpenConnection, Target: "grants", Field: capability}
	case CodeAgentUnavailable, CodeAgentPermissionOff, CodeToolsSwitchOff:
		if b.AgentID != "" {
			return &Fix{Kind: FixOpenAgent, Target: b.AgentID, Field: capability}
		}
	}
	return nil
}

// CapabilitySwitch is an extra switch in the chain of a capability: a global
// setting, the Tools switch of the agent, or the grants of the agent. It
// returns the verdict when the capability is off for the binding, or the zero
// Block when it is on. It runs for every check, so it must be cheap and must
// not block.
type CapabilitySwitch func(ctx context.Context, b connectors.Binding, capability string) Block

// AddCapabilitySwitch adds a switch. The capability is off when any gate says so.
func (c *Connectors) AddCapabilitySwitch(g CapabilitySwitch) {
	c.gmu.Lock()
	defer c.gmu.Unlock()
	c.gates = append(c.gates, g)
}

// offReason runs every switch and returns the refusal that stands first in the
// chain (server, then Tools, then agent), so the answer does not depend on the
// order in which the switches were added.
func (c *Connectors) offReason(ctx context.Context, b connectors.Binding, capability string) Block {
	c.gmu.Lock()
	gates := slices.Clone(c.gates)
	c.gmu.Unlock()
	var first Block
	for _, g := range gates {
		if why := g(ctx, b, capability); why.Off() && (!first.Off() || chainRank(why.Code) < chainRank(first.Code)) {
			first = why
		}
	}
	return first
}

// kindOf finds the running kind that serves a binding.
func (c *Connectors) kindOf(ctx context.Context, b connectors.Binding) *contract.ConnectorKind {
	kind, _ := c.servingKind(ctx, b)
	return kind
}

// servingKind is kindOf for a caller that must not take a failure to ask as
// "no kind runs".
func (c *Connectors) servingKind(ctx context.Context, b connectors.Binding) (*contract.ConnectorKind, error) {
	kinds, err := c.o.Transport.Kinds(ctx)
	if err != nil {
		return nil, fmt.Errorf("studio: list the connector kinds: %w: %w", gateway.ErrUnavailable, err)
	}
	if k, ok := kindFor(kinds, b); ok {
		kind := k.ConnectorKind
		return &kind, nil
	}
	return nil, nil
}

// subjectOf describes the sender of a message that Ingest let in. Listed is
// true only when the sender itself is an entry of the allowlist (ID or
// handle). The entry of a channel or group is matched against the chat, never
// against the sender, and AcceptAny lists nobody: neither makes a sender
// Listed.
func (c *Connectors) subjectOf(b connectors.Binding, m contract.ConnectorMessage, allowlisted bool) AccessSubject {
	channel := !m.Direct && m.Chat != "" && b.Allows(m.Chat, "")
	return AccessSubject{SenderID: m.SenderID, Roles: m.Roles, Allowlisted: allowlisted,
		Listed:     m.SenderID != "" && b.Allows(m.SenderID, m.SenderUsername),
		ViaChannel: channel, ChannelActs: channel && b.ChatTrust(m.Chat) == connectors.TrustAct}
}

// Authorize decides whether the sender of a message may use a capability, and
// records the decision. The message must come from Ingest, which kept only the
// roles that the kind declares. It is the one entry point for a feature that
// needs a sender's right: the confirmation of a proposal by phrase, the switch
// of a trigger that a message fires, a talk-back tool. check, when given, are
// the context rules of the feature (same thread, a fixed list of channels):
// each returns the reason it refuses, or "".
func (c *Connectors) Authorize(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, capability string, check ...func() string) Decision {
	d := Authorize(b, c.kindOf(ctx, b), c.subjectOf(b, m, true), capability, c.o.Clock(), c.offReason(ctx, b, capability))
	if d.Allowed {
		for _, f := range check {
			if why := f(); why != "" {
				d = refusal(b, capability, CodeContextRule, why, nil)
				break
			}
		}
	}
	c.svc.access.record(c.o.Clock(), b, []string{m.SenderID}, m.Roles, d, whereOf(m))
	return d
}

// CeilingAllows tells whether the binding allows the capability to anyone
// now: it is in the ceiling and no switch is off. A feature that runs without
// a sender, such as the runner of a trigger, asks this to pause its work. It
// records nothing.
func (c *Connectors) CeilingAllows(ctx context.Context, b connectors.Binding, capability string) Decision {
	switch {
	case !contract.KnownCapability(capability):
		return refusal(b, capability, CodeUnknownCapability, "not a capability", nil)
	case !slices.Contains(b.Caps, capability):
		return refusal(b, capability, CodeConnectionPermissionOff, "not enabled for this bot", nil)
	}
	if off := c.offReason(ctx, b, capability); off.Off() {
		code := off.Code
		if code == "" {
			code = CodeServerSettingOff
		}
		return refusal(b, capability, code, off.Reason, off.Fix)
	}
	return Decision{Capability: capability, Allowed: true, Via: "binding"}
}

// turnGrant is what the sender of one turn may do. When several senders share
// a turn, it is the intersection.
type turnGrant struct {
	Binding, Kind string
	Senders       []string
	Roles         []string
	Caps          []string
	// Denied says why a capability of the closed list is not held, for the
	// ones that are in the ceiling of the binding. The tools use it to tell
	// the person what the owner can change.
	Denied map[string]string
	// Direct says the chat of the turn is one-to-one (a direct message, a
	// private chat) and Paired that the sender is paired with the bot. Both
	// are false when unknown, and only both together let a note be saved at
	// once (see effectiveSaveLevel). With several senders they hold only when
	// they hold for each.
	Direct, Paired bool
	// Others says that a sender of the turn is not the owner of the
	// connection, or that who wrote is unknown, and Other is the name of the
	// first such sender (see ownerAccount).
	Others bool
	Other  string
	// ByOwner says that what joined a typed turn was work of the owner: the
	// turn holds none of the typed rights then, and it is still the owner's.
	ByOwner bool
	// ImpliedWrite says tools.write is held by this sender for the write tools
	// of an add-on the agent is connected to, although the ceiling does not
	// list it (see impliedWrite). The tool builder still checks the connection.
	// With several senders it holds only when it holds for each.
	ImpliedWrite bool
	// EveryoneWrite says the owner ticked tools.write for the bot and the
	// sender was let in (listed, paired, a role, a channel or a bot that
	// accepts anyone). Only the write tools of an add-on that keeps the owner's
	// own data read it (see everyoneWrite); every other tool still follows
	// Authorize. With several senders it holds only when it holds for each.
	EveryoneWrite bool
	// Sender says how the sender was let in: SenderPaired, SenderListed,
	// SenderRolePrefix+id (shown as "role"), SenderChannelMember, SenderAnyone,
	// or senderMixed for senders that differ. DeniedCodes holds the refusal
	// code of each capability in Denied. Both feed the log of the tool calls.
	Sender      string
	DeniedCodes map[string]string
	// Where is the name of the first sender and the chat of the turn, for the
	// log of the tool decisions. It stays on this process.
	Where eventWhere
	// Who holds the facts of each sender's message, so that work which the
	// turn sets up can be checked against the connection when it runs later
	// (see session.SetBy).
	Who []session.SetBySender
	// Typed says the turn runs what the owner of the chat typed at the web UI.
	// It gives the MCP tools and the LocalAI client tools (see
	// agentToolsAllow) and no other permission, so a Typed grant holds no
	// capability and no sender: a sender's message never shares its turn (see
	// audiencesApart). It is never sent to another process: the mark travels
	// with the waiting message.
	Typed bool
}

// senderMixed is the Sender of a turn with senders who were let in in
// different ways.
const senderMixed = "mixed"

func (g turnGrant) merge(o turnGrant) turnGrant {
	if g.Typed || o.Typed {
		// Typed words and a sender never share a turn. Should they, the turn
		// holds nothing.
		return turnGrant{Typed: g.Typed && o.Typed, ByOwner: (g.Typed || g.ByOwner) && (o.Typed || o.ByOwner), Others: g.Others || o.Others, Other: cmp.Or(g.Other, o.Other)}
	}
	out := turnGrant{Binding: g.Binding, Kind: g.Kind, Direct: g.Direct && o.Direct, Paired: g.Paired && o.Paired, ImpliedWrite: g.ImpliedWrite && o.ImpliedWrite, EveryoneWrite: g.EveryoneWrite && o.EveryoneWrite, Sender: g.Sender, Where: g.Where,
		ByOwner: (g.Typed || g.ByOwner) && (o.Typed || o.ByOwner), Others: g.Others || o.Others, Other: cmp.Or(g.Other, o.Other)}
	if g.Sender != o.Sender {
		out.Sender = senderMixed
	}
	if len(g.DeniedCodes)+len(o.DeniedCodes) > 0 {
		out.DeniedCodes = maps.Clone(g.DeniedCodes)
		if out.DeniedCodes == nil {
			out.DeniedCodes = map[string]string{}
		}
		for k, v := range o.DeniedCodes {
			if _, ok := out.DeniedCodes[k]; !ok {
				out.DeniedCodes[k] = v
			}
		}
	}
	out.Senders = unionOf(g.Senders, o.Senders)
	out.Who = slices.Clone(g.Who)
	for _, s := range o.Who {
		if !slices.ContainsFunc(out.Who, s.Equal) {
			out.Who = append(out.Who, s)
		}
	}
	out.Roles = unionOf(g.Roles, o.Roles)
	if len(g.Denied)+len(o.Denied) > 0 {
		out.Denied = maps.Clone(g.Denied)
		if out.Denied == nil {
			out.Denied = map[string]string{}
		}
		for k, v := range o.Denied {
			if _, ok := out.Denied[k]; !ok {
				out.Denied[k] = v
			}
		}
	}
	for _, c := range g.Caps {
		if slices.Contains(o.Caps, c) {
			out.Caps = append(out.Caps, c)
		}
	}
	return out
}

func unionOf(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func grantOf(w *workerctl.ChatGrant) turnGrant {
	g := turnGrant{Binding: w.Binding, Kind: w.Kind, Senders: w.Senders, Roles: w.Roles, Caps: w.Caps, Denied: w.Denied, Direct: w.Direct, Paired: w.Paired, ImpliedWrite: w.ImpliedWrite, EveryoneWrite: w.EveryoneWrite,
		Sender: w.Sender, DeniedCodes: w.DeniedCodes, Others: !w.Owner, Other: w.Other}
	for _, s := range w.Who {
		g.Who = append(g.Who, session.SetBySender(s))
	}
	return g
}

func (g turnGrant) wire() *workerctl.ChatGrant {
	w := &workerctl.ChatGrant{Binding: g.Binding, Kind: g.Kind, Senders: g.Senders, Roles: g.Roles, Caps: g.Caps, Denied: g.Denied, Direct: g.Direct, Paired: g.Paired, ImpliedWrite: g.ImpliedWrite, EveryoneWrite: g.EveryoneWrite,
		Sender: g.Sender, DeniedCodes: g.DeniedCodes, Owner: !g.Others, Other: g.Other}
	for _, s := range g.Who {
		w.Who = append(w.Who, workerctl.GrantSender(s))
	}
	return w
}

// grantSenderKind says how the sender of a message was let in, in the words of the
// SenderXxx constants: a paired sender, one on the allowlist by name, one with
// a role the kind declares, a bot that accepts anyone, or a member of a listed
// channel.
func grantSenderKind(b connectors.Binding, s AccessSubject, paired bool, kind *contract.ConnectorKind) string {
	switch {
	case paired:
		return SenderPaired
	case s.Listed && s.SenderID != "":
		return SenderListed
	case kind != nil && len(kind.FilterRoles(s.Roles)) > 0:
		return "role"
	case b.AcceptAny:
		return SenderAnyone
	}
	return "channel"
}

// grantFor computes what the sender of a message may do, for the whole closed
// list. It records nothing: the tools record a decision when they use it.
func (c *Connectors) grantFor(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage) turnGrant {
	kind := c.kindOf(ctx, b)
	s := c.subjectOf(b, m, true)
	g := c.grantOfSubject(ctx, b, kind, s, c.o.Clock())
	g.Senders, g.Roles = []string{m.SenderID}, slices.Clone(m.Roles)
	g.Who = []session.SetBySender{{ID: m.SenderID, Username: m.SenderUsername, Chat: m.Chat, Thread: m.Thread,
		Direct: m.Direct, Roles: slices.Clone(m.Roles)}}
	g.Direct, g.Where = m.Direct, whereOf(m)
	g.Sender = grantSenderKind(b, s, g.Paired, kind)
	if !ownerAccount(b, m.SenderID, m.Chat, m.Direct, c.o.Clock()) {
		g.Others, g.Other = true, requesterName(m.SenderName, m.SenderUsername)
	}
	return g
}

// grantOfSubject is what a sender of the kind s may do, for the whole closed
// list: the grant of a turn without the facts of the message. The permission
// view asks it for each kind of sender.
func (c *Connectors) grantOfSubject(ctx context.Context, b connectors.Binding, kind *contract.ConnectorKind, s AccessSubject, now time.Time) turnGrant {
	g := turnGrant{Binding: b.ID, Kind: b.Kind, Paired: s.SenderID != "" && b.IsPaired(s.SenderID, now)}
	off := c.offReason(ctx, b, contract.CapToolsWrite)
	g.ImpliedWrite = impliedWrite(b, s, now, off)
	g.EveryoneWrite = everyoneWrite(b, s, off)
	for _, name := range contract.ConnectorCapabilityNames() {
		d := Authorize(b, kind, s, name, now, c.offReason(ctx, b, name))
		switch {
		case d.Allowed:
			g.Caps = append(g.Caps, name)
		case d.Reason != "":
			if g.Denied == nil {
				g.Denied = map[string]string{}
			}
			// The model and the person read this, so it is the plain
			// sentence of the code, not the English line of the log.
			g.Denied[name] = d.Say()
			if d.Code != "" {
				if g.DeniedCodes == nil {
					g.DeniedCodes = map[string]string{}
				}
				g.DeniedCodes[name] = d.Code
			}
		}
	}
	return g
}

type grantCtxKey struct{}

// withTurnGrant carries the grant of a connector turn to SendBackground, which
// sets it where the turn runs.
func withTurnGrant(ctx context.Context, g turnGrant) context.Context {
	return context.WithValue(ctx, grantCtxKey{}, g)
}

func turnGrantFrom(ctx context.Context) (turnGrant, bool) {
	g, ok := ctx.Value(grantCtxKey{}).(turnGrant)
	return g, ok
}

// Limits of the access state.
const (
	// grantTTL bounds how long a process keeps the grant of a chat whose
	// turn it did not see end (a chat worker). The connector manager ends a
	// grant when its reply ends.
	grantTTL = 2 * time.Hour
	// AccessLogSize is how many recent decisions a process keeps for the
	// settings page of a binding.
	AccessLogSize = 200
	// ToolOutcomesPerBinding is how many tool outcomes a process keeps for a
	// binding, and ToolOutcomeLogSize in all.
	ToolOutcomesPerBinding = 20
	ToolOutcomeLogSize     = 400
)

// AccessEvent is one audited decision. It holds IDs and capability names,
// never message text, pairing codes or tokens.
type AccessEvent struct {
	At      time.Time `json:"at"`
	Binding string    `json:"binding"`
	Kind    string    `json:"kind,omitempty"`
	Senders []string  `json:"senders,omitempty"`
	Roles   []string  `json:"roles,omitempty"`
	// SenderName is the display name of the first sender, and Chat and ChatName
	// the conversation of the message (the ID, and the name when the add-on
	// knows it). All three are optional: an event with no message at hand, such
	// as a preview, has none, and a reader falls back to the IDs.
	SenderName string `json:"sender_name,omitempty"`
	Chat       string `json:"chat,omitempty"`
	ChatName   string `json:"chat_name,omitempty"`
	Capability string `json:"capability"`
	Allowed    bool   `json:"allowed"`
	Via        string `json:"via,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Code is the code of the refusal (see connectorreasons.go).
	Code string `json:"code,omitempty"`
	// The fields below are set by a message the host wrote on its own (see
	// Connectors.Send). They hold where, how long and a hash of the text, and
	// never the text.
	Action  string `json:"action,omitempty"`
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	Length  int    `json:"length,omitempty"`
	Hash    string `json:"hash,omitempty"`
	// The fields below are set by the outcome of a tool call of an add-on (see
	// recordTool). They hold names and codes, never arguments or results. The
	// Capability of such an event is empty.
	Addon string `json:"addon,omitempty"`
	Tool  string `json:"tool,omitempty"`
	// Outcome is ok, denied, held or error; Reason is the code of the cause (see
	// connectortext.ToolReason) and Status the status of the service behind the
	// add-on, when it answered one.
	Outcome string `json:"outcome,omitempty"`
	Status  int    `json:"status,omitempty"`
	// Asker is the sender whose message made the turn that asked for a held
	// write; Senders of the event is who answered it.
	Asker string `json:"asker,omitempty"`
}

type heldGrant struct {
	turnGrant
	at time.Time
	// turn numbers the turn that holds the grant of a chat. A turn that goes
	// on by itself keeps the number.
	turn uint64
}

// accessState holds the grants of the running connector turns of this process
// and the recent decisions. The zero value is ready.
type accessState struct {
	mu     sync.Mutex
	grants map[string]heldGrant // by chat
	// waiting holds the grant of each message that waits for a turn, by chat
	// and then by the ID of the waiting message (see hold).
	waiting map[string]map[string]heldGrant
	// expected holds the grant of a message that is being queued: from before
	// the store takes the message until its ID is known. A turn that takes
	// the message in that gap finds its grant here, by sender.
	expected map[string][]expectation
	// subs ties the chat of a sub-agent to the turn that started it.
	subs map[string]subGrant
	// standing holds, by chat, the record of a running turn that somebody set
	// up earlier (see session.SetBy). It is apart from grants because it gives
	// the MCP tools and the LocalAI client tools and no other permission. It
	// is per instance: each turn takes it from the stored record at its start.
	standing map[string]*session.SetBy
	// byItself marks the chats whose running turn no person's message started.
	byItself map[string]bool
	// turns is the last number given to a heldGrant.
	turns uint64
	log   []AccessEvent
	// tools holds the latest outcomes of the tool calls of add-ons, at most
	// ToolOutcomesPerBinding for each binding and ToolOutcomeLogSize in all.
	tools []AccessEvent
}

// set gives a turn of chat its grant. The grant lifetime is wall time, not the
// clock of the connector manager, so a frontend and a worker agree and a test
// clock cannot expire a grant.
func (a *accessState) set(chat string, g turnGrant) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, h := range a.grants {
		if now.Sub(h.at) > grantTTL {
			delete(a.grants, id)
		}
	}
	a.turns++
	a.putLocked(chat, heldGrant{turnGrant: g, at: now, turn: a.turns})
}

func (a *accessState) putLocked(chat string, h heldGrant) {
	if a.grants == nil {
		a.grants = map[string]heldGrant{}
	}
	a.grants[chat] = h
}

// narrow leaves the running turn of chat with what it holds and g holds too. A
// turn that holds nothing stays so.
func (a *accessState) narrow(chat string, g turnGrant) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if h, ok := a.grants[chat]; ok {
		h.turnGrant = h.turnGrant.merge(g)
		a.grants[chat] = h
	}
}

// end takes the grant away from a turn of chat that ends: what its sender may
// do ends with it. It returns the grant for a turn that goes on by itself.
func (a *accessState) end(chat string) *heldGrant {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.standing, chat)
	h, ok := a.grants[chat]
	if !ok {
		return nil
	}
	delete(a.grants, chat)
	return &h
}

// goOn gives the turn that continues an ended one, such as the next turn of a
// goal, the grant that end returned, with the age it had. The right of a typed
// message is not passed on: no one typed what starts that turn.
func (a *accessState) goOn(chat string, h *heldGrant) {
	if h == nil || h.Typed {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.putLocked(chat, *h)
}

// hold keeps the grant of the sender with a message that waits for a turn. The
// turn that takes the message holds what this grant allows and no more, so a
// message never runs under the grant of another sender (see carried).
func (a *accessState) hold(chat, id string, g turnGrant) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.waiting == nil {
		a.waiting = map[string]map[string]heldGrant{}
	}
	for c, m := range a.waiting {
		for i, h := range m {
			if now.Sub(h.at) > grantTTL {
				delete(m, i)
			}
		}
		if len(m) == 0 {
			delete(a.waiting, c)
		}
	}
	if a.waiting[chat] == nil {
		a.waiting[chat] = map[string]heldGrant{}
	}
	a.waiting[chat][id] = heldGrant{turnGrant: g, at: now}
}

type expectation struct {
	sender string
	heldGrant
}

// expect keeps the grant of a message that is about to be queued, before the
// message can be taken. The caller calls the returned function once hold has
// the message ID, or when the queue failed.
func (a *accessState) expect(chat, sender string, g turnGrant) func() {
	e := expectation{sender: sender, heldGrant: heldGrant{turnGrant: g, at: time.Now()}}
	a.mu.Lock()
	if a.expected == nil {
		a.expected = map[string][]expectation{}
	}
	a.expected[chat] = append(a.expected[chat], e)
	a.mu.Unlock()
	released := false
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if released {
			return
		}
		released = true
		for i, x := range a.expected[chat] {
			if x.at == e.at && x.sender == e.sender {
				a.expected[chat] = slices.Delete(a.expected[chat], i, i+1)
				break
			}
		}
		if len(a.expected[chat]) == 0 {
			delete(a.expected, chat)
		}
	}
}

// forget drops what the state keeps for a chat that is gone.
func (a *accessState) forget(chat string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.waiting, chat)
	delete(a.grants, chat)
	delete(a.expected, chat)
	delete(a.standing, chat)
}

// drop forgets the grants of waiting messages that a turn has taken.
func (a *accessState) drop(chat string, ids []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range ids {
		delete(a.waiting[chat], id)
	}
	if len(a.waiting[chat]) == 0 {
		delete(a.waiting, chat)
	}
}

// carried is the grant of a turn that carries the waiting messages taken and,
// when own is true, one message of its own. It is the intersection of the
// grants of the senders of all these messages. A message of a connector whose
// grant is not known here (it waited on another process, or before a restart,
// or its grant expired) gives the empty grant: the turn fails closed. So does
// a message that names no sender in a turn that also carries a message of a
// connector. It reports false when no message of the turn comes from a
// connector, and the grant of the chat is not this function's to decide then.
func (a *accessState) carried(chat string, own bool, ownGrant *turnGrant, ownSender *session.Sender, taken []store.Pending) (turnGrant, bool) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	var gs []turnGrant
	connector, unknown := false, false
	judge := func(g *heldGrant, sender *session.Sender) {
		switch {
		case g != nil && now.Sub(g.at) <= grantTTL:
			connector = true
			gs = append(gs, g.turnGrant)
		case g != nil || sender != nil:
			connector, unknown = true, true
		default:
			unknown = true
		}
	}
	for _, t := range taken {
		var g *heldGrant
		if t.Typed {
			// The mark is stored with the message, so it is known on any
			// process and after a restart. It ages as a sender's grant does.
			judge(&heldGrant{turnGrant: turnGrant{Typed: true}, at: t.At}, nil)
			continue
		}
		if h, ok := a.waiting[chat][t.ID]; ok {
			g = &h
		} else if t.Sender != nil {
			// The message is taken before its grant has its ID: use what is
			// expected for the sender, all of it when there are several. The
			// match is by sender, so an earlier message of the same sender
			// that has no stored grant borrows the grant of that sender's
			// newer message. Both are the same sender's, so no other sender's
			// rights are involved.
			for _, e := range a.expected[chat] {
				if e.sender != t.Sender.ID {
					continue
				}
				if g == nil {
					h := e.heldGrant
					g = &h
				} else {
					g.turnGrant = g.turnGrant.merge(e.turnGrant)
				}
			}
		}
		judge(g, t.Sender)
	}
	if own {
		var g *heldGrant
		if ownGrant != nil {
			g = &heldGrant{turnGrant: *ownGrant, at: now}
		}
		judge(g, ownSender)
	}
	if !connector {
		return turnGrant{}, false
	}
	if unknown || len(gs) == 0 {
		out := turnGrant{Others: true}
		for _, g := range gs {
			out.Binding, out.Kind = cmp.Or(out.Binding, g.Binding), cmp.Or(out.Kind, g.Kind)
			out.Other = cmp.Or(out.Other, g.Other)
		}
		return out, true
	}
	out := gs[0]
	for _, g := range gs[1:] {
		out = out.merge(g)
	}
	return out, true
}

// subGrant is what the chat that started a sub-agent held at that moment.
type subGrant struct {
	parent string
	heldGrant
}

// inherit ties the sub-agent chat to the grant of the running turn of parent.
// The sub-agent holds what that turn holds now and also held at this call, and
// nothing once the turn has ended: a later turn of the chat gives it nothing
// back. A parent with no grant gives none. The tie is in memory only: after a
// restart, or on another process, the sub-agent holds nothing.
func (a *accessState) inherit(child, parent string) {
	g, ok := a.get(parent)
	if !ok {
		return
	}
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	turn := a.grants[parent].turn
	if a.subs == nil {
		a.subs = map[string]subGrant{}
	}
	for id, h := range a.subs {
		if now.Sub(h.at) > grantTTL {
			delete(a.subs, id)
		}
	}
	a.subs[child] = subGrant{parent: parent, heldGrant: heldGrant{turnGrant: g, at: now, turn: turn}}
}

// setStanding records who set up the turn of chat that starts. A nil by takes
// an older record away.
func (a *accessState) setStanding(chat string, by *session.SetBy) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if by == nil {
		delete(a.standing, chat)
		return
	}
	if a.standing == nil {
		a.standing = map[string]*session.SetBy{}
	}
	a.standing[chat] = by.Clone()
}

// setSelfStarted records whether the turn of chat that starts was started by
// no message of a person: a loop, a wait, a goal, a report or the host.
func (a *accessState) setSelfStarted(chat string, by bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !by {
		delete(a.byItself, chat)
		return
	}
	if a.byItself == nil {
		a.byItself = map[string]bool{}
	}
	a.byItself[chat] = true
}

func (a *accessState) selfStarted(chat string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.byItself[chat]
}

// standingOf is the record of the running turn of chat, or nil.
func (a *accessState) standingOf(chat string) *session.SetBy {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.standing[chat].Clone()
}

func (a *accessState) clear(chat string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.grants, chat)
}

func (a *accessState) get(chat string) (turnGrant, bool) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	sub, child := a.subs[chat]
	if child {
		chat = sub.parent
	}
	h, ok := a.grants[chat]
	if !ok || now.Sub(h.at) > grantTTL || (child && h.turn != sub.turn) {
		return turnGrant{}, false
	}
	if child {
		return sub.merge(h.turnGrant), true
	}
	return h.turnGrant, true
}

func (a *accessState) record(now time.Time, b connectors.Binding, senders, roles []string, d Decision, where ...eventWhere) {
	e := AccessEvent{At: now.UTC(), Binding: b.ID, Kind: b.Kind, Senders: senders, Roles: roles,
		Capability: d.Capability, Allowed: d.Allowed, Via: d.Via, Reason: d.Reason, Code: d.Code}
	if len(where) > 0 {
		e.SenderName, e.Chat, e.ChatName = where[0].SenderName, where[0].Chat, where[0].ChatName
	}
	a.append(e)
}

func (a *accessState) append(e AccessEvent) {
	slog.Info("studio: connector access", "binding", e.Binding, "kind", e.Kind, "senders", e.Senders, "roles", e.Roles,
		"capability", e.Capability, "allowed", e.Allowed, "via", e.Via, "code", e.Code, "reason", e.Reason)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.log = append(a.log, e)
	if len(a.log) > AccessLogSize {
		a.log = slices.Clone(a.log[len(a.log)-AccessLogSize:])
	}
}

// eventWhere is who and where an event came from, when the message is at hand.
type eventWhere struct{ SenderName, Chat, ChatName string }

// whereOf reads it from a message: the display name, else the username.
func whereOf(m contract.ConnectorMessage) eventWhere {
	name := m.SenderName
	if name == "" {
		name = m.SenderUsername
	}
	return eventWhere{SenderName: name, Chat: m.Chat, ChatName: m.ChatName}
}

// recordTool keeps the outcome of a tool call for the settings page of the
// binding it names. The oldest events of that binding go first.
func (a *accessState) recordTool(e AccessEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tools = append(a.tools, e)
	n := 0
	for i := len(a.tools) - 1; i >= 0; i-- {
		if a.tools[i].Binding != e.Binding {
			continue
		}
		if n++; n > ToolOutcomesPerBinding {
			a.tools = slices.Delete(a.tools, i, i+1)
		}
	}
	if len(a.tools) > ToolOutcomeLogSize {
		a.tools = slices.Clone(a.tools[len(a.tools)-ToolOutcomeLogSize:])
	}
}

// recentTools returns the newest tool outcomes of a binding, newest first.
func (a *accessState) recentTools(binding string, limit int) []AccessEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []AccessEvent
	for i := len(a.tools) - 1; i >= 0 && len(out) < limit; i-- {
		if a.tools[i].Binding == binding {
			out = append(out, a.tools[i])
		}
	}
	return out
}

// recent returns the newest decisions of a binding, newest first.
func (a *accessState) recent(binding string, limit int) []AccessEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []AccessEvent
	for i := len(a.log) - 1; i >= 0 && len(out) < limit; i-- {
		if a.log[i].Binding == binding {
			out = append(out, a.log[i])
		}
	}
	return out
}

// turnAllow is the check that the tools of a connector chat use. A chat with
// no grant (no sender started the turn: a loop, an owner typing in Studio, a
// grant that expired) holds nothing.
func (s *Service) turnAllow(chat string) (allow func(string) (bool, string), audit func(string, bool, string)) {
	allow = func(capability string) (bool, string) {
		g, ok := s.access.get(chat)
		switch {
		case !ok || g.Typed:
			return false, "no sender of this conversation is authorized for " + capability
		case slices.Contains(g.Caps, capability):
			return true, ""
		}
		if why := g.Denied[capability]; why != "" {
			return false, why
		}
		return false, BlockSay(CodeConnectionPermissionOff, capability)
	}
	audit = func(capability string, ok bool, reason string) {
		g, _ := s.access.get(chat)
		if g.Typed {
			// The log is of what senders did.
			return
		}
		d := Decision{Capability: capability, Allowed: ok, Reason: reason}
		if ok {
			d.Via = "turn"
		}
		s.access.record(s.now(), connectors.Binding{ID: g.Binding, Kind: g.Kind}, g.Senders, g.Roles, d, g.Where)
	}
	return allow, audit
}

// messagingFacts says whether the chat of the running turn is one-to-one and
// its sender paired. Without a grant (no turn of a sender runs) both are false:
// an unknown chat counts as a group and an unknown sender as unpaired.
func (s *Service) messagingFacts(chat string) (direct, paired bool) {
	g, ok := s.access.get(chat)
	if !ok {
		return false, false
	}
	return g.Direct, g.Paired
}

// NotesReadCapability names the decision that says whether a sender's turn
// reads the owner's personal notes. It is not on the closed list of
// capabilities: the owner cannot tick it, and no grant gives it. A paired
// sender holds it and nobody else (see Service.personalNotesOpen); the
// notes of the conversation itself are read whatever the answer.
const NotesReadCapability = "notes.read"

// notesDecision is the verdict of the read rule for a kind of sender, on the
// same terms as the turn applies it.
func notesDecision(b connectors.Binding, s AccessSubject, now time.Time) Decision {
	if b.CredentialsOnly() {
		return refusal(b, NotesReadCapability, CodeNoAgent, "this connection has no agent: it holds credentials only", nil)
	}
	if s.SenderID != "" && b.IsPaired(s.SenderID, now) {
		return Decision{Capability: NotesReadCapability, Allowed: true, Via: "paired"}
	}
	return refusal(b, NotesReadCapability, CodeSenderNeedsPairing,
		"the personal notes of the owner are read only for a verified person, one that the owner verified with this bot", nil)
}

// AccessSubjectView is what one kind of sender may do on a binding.
type AccessSubjectView struct {
	// ID is "listed" (a sender on the allowlist by ID or name), "anyone" (a
	// sender let in by a listed channel, with no role), "paired", or
	// "role:<id>".
	ID    string `json:"id"`
	Title string `json:"title"`
	// Decisions has one entry for each capability of the closed list, then
	// the one of NotesReadCapability.
	Decisions []Decision `json:"decisions"`
	// NoteSave is set only when the agent of the binding has the rule Save it
	// and tell me (auto): "now" when a note from this kind of sender, in a
	// one-to-one chat, is saved at once with an Undo, and "ask" when it waits
	// for the owner. It is empty for every other agent rule.
	NoteSave string `json:"note_save,omitempty" enums:"now,ask"`
}

// noteSaveOf says how a note from a kind of sender is saved on the binding, but
// only for an agent whose rule is auto (see AccessSubjectView.NoteSave). It
// asks effectiveSaveLevel for a one-to-one chat; a sender that is not paired
// never gets "now".
func (s *Service) noteSaveOf(ctx context.Context, b connectors.Binding, paired bool) string {
	if b.AgentID == "" || s.changes == nil || s.agentMemorySave(ctx, b.Owner, b.AgentID) != agents.MemorySaveAuto {
		return ""
	}
	level := effectiveSaveLevel(SaveInputs{User: s.changes.storedSaveMode(ctx, b.Owner), Agent: agents.MemorySaveAuto,
		Messaging: s.changes.storedMessagingSave(ctx, b.Owner), Origin: session.OriginConnector, Direct: true, Paired: paired})
	if level == SaveAuto {
		return "now"
	}
	return "ask"
}

// AccessView is the effective permissions of a binding, for the settings page
// of the add-on that serves it, with the recent decisions of this process.
type AccessView struct {
	Binding  string              `json:"binding"`
	Subjects []AccessSubjectView `json:"subjects"`
	Recent   []AccessEvent       `json:"recent"`
	// ToolOutcomes are the latest outcomes of add-on tool calls that used this
	// binding, newest first, at most ToolOutcomesPerBinding.
	ToolOutcomes []AccessEvent `json:"tool_outcomes,omitempty"`
	// Approvals lists the tools of the binding's add-on whose confirmation the
	// owner can relax, and says for whom each one runs without asking now.
	Approvals []ToolApproval `json:"approvals,omitempty"`
	// Preview is true when the view describes a draft that is not saved.
	Preview bool `json:"preview,omitempty"`
	// AddonTools lists the tools of the add-ons the binding's agent uses that a
	// permission of this binding decides, so the owner sees which tools a
	// missing tick holds back. The decision itself is in Subjects, under the
	// capability.
	AddonTools []AddonToolHold `json:"addon_tools,omitempty"`
	// AddonToolsUnknown says that the tools of an add-on of the agent cannot
	// be read now, so AddonTools is not the whole list.
	AddonToolsUnknown bool `json:"addon_tools_unknown,omitempty"`
	// ProposalMode is what the connection does with a trigger the agent
	// proposes: ask, auto or auto_readonly. The page shows "Asks first" next
	// to the permission to propose triggers when it is not auto.
	ProposalMode string `json:"proposal_mode,omitempty"`
}

// AddonToolHold names the tools of one add-on that need one capability of the
// binding in a messaging chat (see AddonTool.Permission).
type AddonToolHold struct {
	Addon      string   `json:"addon"`
	Capability string   `json:"capability"`
	Tools      []string `json:"tools"`
	// OwnData says that the add-on keeps the owner's own data: with
	// tools.write ticked, every sender the bot lets in runs these tools.
	OwnData bool `json:"own_data,omitempty"`
	// Decisions says for the capability tools.write, by the ID of each subject
	// of the view, whether the tools run for that sender, by the rule of the
	// turn. Via is "own-data" or "agent-connection" when a rule other than the
	// permission of the sender opens them. It is empty for other capabilities:
	// the decision of the subject holds there.
	Decisions map[string]Decision `json:"decisions,omitempty"`
	// Connections are the connections of the add-on that the agent selected,
	// with their write modes, for the capability tools.write. Empty for
	// other capabilities and when the agent selected none.
	Connections []AddonToolConnection `json:"connections,omitempty"`
	// WithoutTick lists the senders who use these tools although the
	// connection does not list the capability ("paired"), because the agent is
	// connected, or the add-on only keeps the owner's own data. It is empty when
	// the tick is set, when the owner took it away (TickRemoved), when every
	// selected connection is in write mode off, and while a switch is off.
	WithoutTick []string `json:"without_tick,omitempty"`
	// TickRemoved says the owner took the tick away, so no sender is covered
	// without it.
	TickRemoved bool `json:"tick_removed,omitempty"`
	// connected is the argument of addonGate for these tools.
	connected bool
}

// AddonToolConnection is a connection the agent selected for an add-on.
type AddonToolConnection struct {
	Name      string `json:"name"`
	WriteMode string `json:"write_mode"`
}

// addonToolHolds lists the tools of the add-ons that the agent of b names and
// that a messaging chat holds to a capability. A doubt (no broker, an agent
// that cannot be read) lists none.
func (c *Connectors) addonToolHolds(ctx context.Context, b connectors.Binding) []AddonToolHold {
	holds, _, _, _ := c.addonToolHoldsWith(ctx, b)
	return holds
}

// addonToolHoldsWith is addonToolHolds that also returns the connections of all
// the add-ons whose write tools a paired sender uses without the tick, whether
// an add-on of the agent could not be read, and whether a connection could not.
func (c *Connectors) addonToolHoldsWith(ctx context.Context, b connectors.Binding) ([]AddonToolHold, []AgentConnection, bool, bool) {
	if b.AgentID == "" || c.svc.d.AddonTools == nil || c.svc.d.Agents == nil {
		return nil, nil, false, false
	}
	ag, err := c.svc.d.Agents.Get(ctx, principal(b.Owner), b.AgentID)
	if err == nil {
		ag, err = c.svc.runtimeAgentVia(ctx, principal(b.Owner), ag, true)
	}
	if err != nil {
		return nil, nil, true, false
	}
	tools, err := c.svc.d.AddonTools.Tools(ctx, principal(b.Owner))
	if err != nil {
		return nil, nil, true, false
	}
	unknown := slices.ContainsFunc(ag.Addons, func(id string) bool {
		return !slices.ContainsFunc(tools, func(t AddonTool) bool { return t.AddonID == id })
	})
	var out []AddonToolHold
	credentialed := map[string]bool{}
	for _, t := range tools {
		if t.Permission == "" || !slices.Contains(ag.Addons, t.AddonID) {
			continue
		}
		name := t.Tool
		if name == "" {
			name = t.Name
		}
		i := slices.IndexFunc(out, func(h AddonToolHold) bool { return h.Addon == t.AddonID && h.Capability == t.Permission })
		if i < 0 {
			out = append(out, AddonToolHold{Addon: t.AddonID, Capability: t.Permission, OwnData: t.OwnerData && t.Permission == contract.CapToolsWrite})
			i = len(out) - 1
			credentialed[t.AddonID] = t.Credentialed
		}
		out[i].Tools = append(out[i].Tools, name)
	}
	var covered []AgentConnection
	unread := false
	for i := range out {
		slices.Sort(out[i].Tools)
		h := &out[i]
		if h.Capability != contract.CapToolsWrite {
			continue
		}
		conns, err := c.agentConnectionsOf(ctx, b, ag, h.Addon)
		unread = unread || err != nil
		for _, x := range conns {
			h.Connections = append(h.Connections, AddonToolConnection{Name: x.Name, WriteMode: x.WriteMode})
		}
		h.TickRemoved = b.WriteTickRemoved && !slices.Contains(b.Caps, h.Capability)
		h.connected = writeConnected(credentialed[h.Addon], h.OwnData, func() bool { return len(writeModeOn(conns)) > 0 })
		sender := AccessSubject{SenderID: "paired", Allowlisted: true}
		paired := b
		paired.Paired = []connectors.PairedSender{{SenderID: "paired", At: c.o.Clock()}}
		if impliedWrite(paired, sender, c.o.Clock(), c.offReason(ctx, b, h.Capability)) && h.connected {
			h.WithoutTick = []string{SenderPaired}
			covered = append(covered, conns...)
		}
	}
	slices.SortFunc(out, func(x, y AddonToolHold) int {
		return strings.Compare(x.Addon+"\x00"+x.Capability, y.Addon+"\x00"+y.Capability)
	})
	return out, covered, unknown, unread
}

// agentConnectionsOf lists the connections the agent ag selected for the
// add-on, with their write modes (the second rule of ConnectionsOf). An agent
// with no selection gives none: the chat does not fill the gap.
func (c *Connectors) agentConnectionsOf(ctx context.Context, b connectors.Binding, ag agents.Agent, addonID string) ([]AgentConnection, error) {
	ids := ag.Connections[addonID]
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := c.Connections(ctx, b.Owner, addonID)
	if err != nil {
		return nil, err
	}
	var set ConnectionSet
	for _, x := range list {
		if slices.Contains(ids, x.ID) {
			set.Items = append(set.Items, x)
		}
	}
	return c.agentConnections(ctx, b.Owner, addonID, set), nil
}

// ToolApproval is the confirmation of one tool that the owner may relax (see
// contract.ToolDefinition.ApprovalOverridable).
type ToolApproval struct {
	// Tool is the name of the tool inside the add-on.
	Tool string `json:"tool"`
	// Skip is the owner's setting: true when the owner chose not to be asked.
	Skip bool `json:"skip"`
	// RunsWithoutAsking says who the tool runs for without a confirmation right
	// now: "owner" (the owner's own chats) and "paired" (a sender paired with
	// the bot in a messaging chat). It is empty when the setting is on ask, or
	// when the write mode of the binding is off. Every other sender, a listed
	// one, one let in because the bot accepts anyone, and a role, is still
	// asked, and so is a trigger, a job and a sub-agent.
	RunsWithoutAsking []string `json:"runs_without_asking,omitempty"`
}

// Access explains what each kind of sender may do on a binding, by running
// Authorize for a sender with no role, a paired sender and a sender of each
// role the kind declares. Nothing in it is a guess: it is the same function
// the turns use.
func (c *Connectors) Access(ctx context.Context, user, id string) (AccessView, error) {
	b, err := c.owned(ctx, user, id)
	if err != nil {
		return AccessView{}, err
	}
	out := c.accessOf(ctx, b, "")
	out.Recent = c.svc.access.recent(b.ID, 50)
	out.ToolOutcomes = c.svc.access.recentTools(b.ID, ToolOutcomesPerBinding)
	return out, nil
}

// The kinds of sender that a preview can ask for. SenderChannelMember and
// SenderAnyone both mean a sender let in without being on the list by name;
// the answer lists it as "anyone".
const (
	SenderListed        = "listed"
	SenderPaired        = "paired"
	SenderChannelMember = "channel_member"
	SenderAnyone        = "anyone"
	// SenderChannelActs is a sender let in through a channel that the owner set
	// to Let everyone here ask for actions.
	SenderChannelActs = "channel_acts"
	SenderRolePrefix  = "role:"
)

// AccessDraft is the state of a connection as the form holds it, before it is
// saved. A field that is nil (or an empty Kind) keeps what is saved. Only the
// fields that the permission chain reads are here. There is no token: a
// preview never takes one, and never returns one.
type AccessDraft struct {
	// Kind is read only for a connection that is not saved yet (the id "new").
	Kind      string
	AgentID   *string
	AcceptAny *bool
	Allow     []string
	// AllowTrust is the trust level of the chat entries of Allow. Nil keeps the
	// saved levels.
	AllowTrust map[string]string
	// Channels are the places the bot may post, as the form lists them. Nil
	// keeps the saved list.
	Channels []connectors.Channel
	// ApprovalMode is the form's choice for triggers that the agent proposes
	// (ask, auto or auto_readonly). Nil keeps the saved one. It is shown in the
	// view as ProposalMode and decides nothing here.
	ApprovalMode *string
	Caps         []string
	Grants       []connectors.RoleGrant
	// Sender, when set, limits the answer to one kind of sender: "listed",
	// "paired", "channel_member", "anyone" or "role:<id>".
	Sender string
}

// ErrBadSender means a preview asked for a kind of sender that does not exist.
var ErrBadSender error = &connectors.InvalidError{Reason: "sender must be listed, paired, channel_member, channel_acts, anyone or role:<id>"}

// NewConnectionID is the id under which a preview describes a connection that
// is not saved yet.
const NewConnectionID = "new"

// AccessPreview answers like Access for the state in the draft, which is not
// saved. It writes nothing, records no decision and returns nothing from the
// token: the binding's stored secrets are not read. The chain is the one the
// turns use, run on the draft.
func (c *Connectors) AccessPreview(ctx context.Context, user, id string, d AccessDraft) (AccessView, error) {
	var b connectors.Binding
	if id == NewConnectionID {
		if d.Kind == "" {
			return AccessView{}, connectorBad("a connection that is not saved needs a kind")
		}
		k, err := c.resolveAddon(ctx, user, d.Kind)
		if err != nil {
			return AccessView{}, err
		}
		b = connectors.Binding{ID: NewConnectionID, Owner: principal(user), Kind: d.Kind, AddonID: k.AddonID}
	} else {
		var err error
		if b, err = c.owned(ctx, user, id); err != nil {
			return AccessView{}, err
		}
	}
	b.Token = nil // the preview never needs it, so it never holds it
	if d.AgentID != nil {
		b.AgentID = *d.AgentID
	}
	if d.AcceptAny != nil {
		b.AcceptAny = *d.AcceptAny
	}
	if d.Allow != nil {
		b.Allow = slices.Clone(d.Allow)
	}
	if d.AllowTrust != nil {
		b.AllowTrust = maps.Clone(d.AllowTrust)
	}
	for k := range b.AllowTrust {
		if !slices.Contains(b.Allow, k) {
			delete(b.AllowTrust, k)
		}
	}
	if d.Channels != nil {
		b.Channels = slices.Clone(d.Channels)
	}
	if d.ApprovalMode != nil {
		switch m := *d.ApprovalMode; m {
		case "", connectors.ApprovalAsk, connectors.ApprovalAuto, connectors.ApprovalAutoReadonly:
			b.Approval.Mode = m
		default:
			return AccessView{}, connectorBad("approval_mode must be ask, auto or auto_readonly")
		}
	}
	if d.Caps != nil {
		b.WriteTickRemoved = writeTickRemoved(b.Caps, d.Caps, b.WriteTickRemoved)
		b.Caps = slices.Clone(d.Caps)
	}
	if d.Grants != nil {
		b.Grants = slices.Clone(d.Grants)
	}
	switch s := d.Sender; {
	case s == "", s == SenderListed, s == SenderPaired, s == SenderChannelMember, s == SenderAnyone, s == SenderChannelActs:
	case strings.HasPrefix(s, SenderRolePrefix):
		kind := c.kindOf(ctx, b)
		if kind == nil || !slices.ContainsFunc(kind.Roles, func(r contract.ConnectorRole) bool { return SenderRolePrefix+r.ID == s }) {
			return AccessView{}, ErrBadSender
		}
	default:
		return AccessView{}, ErrBadSender
	}
	out := c.accessOf(ctx, b, d.Sender)
	out.Preview = true
	return out, nil
}

// accessOf runs the chain for each kind of sender of a binding, or for the one
// kind asked for. It is the one computation behind the saved view and the
// preview.
func (c *Connectors) accessOf(ctx context.Context, b connectors.Binding, only string) AccessView {
	kind := c.kindOf(ctx, b)
	now := c.o.Clock()
	holds, covered, unknown, unread := c.addonToolHoldsWith(ctx, b)
	sight := c.sightOf(ctx, b)
	unread = unread || sight.unread
	view := func(id, title string, bind connectors.Binding, s AccessSubject) AccessSubjectView {
		v := AccessSubjectView{ID: id, Title: title}
		// What the gate of a turn of this sender answers for the write tools
		// of each add-on.
		g := c.grantOfSubject(ctx, bind, kind, s, now)
		general := Authorize(bind, kind, s, contract.CapToolsWrite, now, c.offReason(ctx, b, contract.CapToolsWrite))
		writes, open, openVia := 0, 0, ViaAgentConnection
		for i := range holds {
			h := &holds[i]
			if h.Capability != contract.CapToolsWrite {
				continue
			}
			d := general
			if ok, via := addonGate(g, h.Capability, h.connected, h.OwnData); ok && via != "" {
				d = Decision{Capability: h.Capability, Allowed: true, Via: via}
			}
			// The rule for a paired sender reads the connections of the
			// agent: what could not be read is not refused for certain.
			if off := c.offReason(ctx, b, h.Capability); !d.Allowed && unread && impliedWrite(bind, s, now, off) {
				d = notKnown(b, h.Capability, CodeNotRead)
			}
			if h.Decisions == nil {
				h.Decisions = map[string]Decision{}
			}
			h.Decisions[id] = d
			writes++
			if d.Allowed {
				open++
			}
			if d.Via == ViaOwnData {
				openVia = ViaOwnData
			}
		}
		for _, name := range contract.ConnectorCapabilityNames() {
			if name == contract.CapToolsWrite {
				// The MCP and LocalAI tools of the agent and the write tools
				// of the add-ons it is connected to need no tick for the owner
				// and paired senders.
				off := c.offReason(ctx, b, name)
				d := AuthorizeConnected(bind, kind, s, now, off, covered)
				implied := impliedWrite(bind, s, now, off)
				if !d.Allowed && sight.acts && implied {
					d = Decision{Capability: name, Allowed: true, Via: ViaAgentConnection}
				}
				// Without MCP and LocalAI tools the permission covers the
				// add-on tools only. When all of them run for this sender,
				// nothing of it is refused.
				if !d.Allowed && !sight.acts && !unknown && !unread && !sight.handover && writes > 0 && open == writes {
					d = Decision{Capability: name, Allowed: true, Via: openVia}
				}
				switch {
				case d.Allowed:
				case implied && (unread || unknown):
					d = notKnown(b, name, CodeNotRead)
				case implied && sight.handover:
					d = notKnown(b, name, CodeOwnAccountsOnly)
				// The switch of the resources asks for the MCP tools, so a
				// failed read can put it on.
				case unread && (d.Code == CodeAgentUnavailable || d.Code == CodeAgentResourcesNone || d.Code == CodeAgentResourcesReadOnly):
					d = notKnown(b, name, CodeNotRead)
				}
				v.Decisions = append(v.Decisions, d)
				continue
			}
			d := Authorize(bind, kind, s, name, now, c.offReason(ctx, b, name))
			if unread && d.Code == CodeAgentUnavailable {
				d = notKnown(b, name, CodeNotRead)
			}
			v.Decisions = append(v.Decisions, d)
		}
		v.Decisions = append(v.Decisions, notesDecision(bind, s, now))
		v.NoteSave = c.svc.noteSaveOf(ctx, b, bind.IsPaired(s.SenderID, now))
		return v
	}
	want := func(id string) bool {
		if only == SenderChannelMember {
			only = SenderAnyone
		}
		return only == "" || only == id
	}
	// The subjects fill the maps of holds, which out.AddonTools shares.
	out := AccessView{Binding: b.ID, Approvals: c.svc.approvalsOf(ctx, b), AddonTools: holds, AddonToolsUnknown: unknown, ProposalMode: b.Approval.ModeOrDefault()}
	if want("listed") {
		out.Subjects = append(out.Subjects, view("listed", "A listed person", b, AccessSubject{SenderID: "x", Allowlisted: true, Listed: true}))
	}
	if want("anyone") {
		out.Subjects = append(out.Subjects, view("anyone", "A sender let in through a listed channel", b, AccessSubject{SenderID: "x", Allowlisted: true, ViaChannel: true}))
	}
	if want("channel_acts") {
		out.Subjects = append(out.Subjects, view("channel_acts", "A sender in a channel set to let everyone act", b, AccessSubject{SenderID: "x", Allowlisted: true, ViaChannel: true, ChannelActs: true}))
	}
	if want("paired") {
		paired := b
		paired.Paired = []connectors.PairedSender{{SenderID: "paired", At: now}}
		out.Subjects = append(out.Subjects, view("paired", "A verified person", paired, AccessSubject{SenderID: "paired", Allowlisted: true}))
	}
	if kind != nil {
		for _, r := range kind.Roles {
			if want("role:" + r.ID) {
				out.Subjects = append(out.Subjects, view("role:"+r.ID, r.Title, b, AccessSubject{SenderID: "x", Allowlisted: true, Roles: []string{r.ID}}))
			}
		}
	}
	return out
}

// CapabilityGate returns the gate that answers the questions of the features
// that act from a connector chat (see Service.SetCapabilityGate) with
// Authorize. A question without a sender, such as the tools of a turn or a run
// that is due, gets the binding's answer: the capability is in its ceiling and
// no switch is off. A question with a sender gets the full check for that
// sender. A request marked Sensitive ignores roles, so only a paired sender
// passes. Any doubt (unknown binding, other owner) is a no.
func (c *Connectors) CapabilityGate() CapabilityGate {
	return CapabilityGateFunc(func(ctx context.Context, r CapabilityRequest) bool {
		b, err := c.o.Store.GetBinding(ctx, r.Binding)
		if err != nil || (r.Owner != "" && b.Owner != r.Owner) {
			return false
		}
		if r.Sender == "" {
			return c.CeilingAllows(ctx, b, r.Capability).Allowed
		}
		roles := r.Roles
		listed := b.Allows(r.Sender, r.Username)
		channel := !r.Direct && r.Chat != "" && b.Allows(r.Chat, "")
		acts := channel && b.ChatTrust(r.Chat) == connectors.TrustAct
		if r.Sensitive {
			roles, listed, acts = nil, false, false
		}
		d := Authorize(b, c.kindOf(ctx, b), AccessSubject{SenderID: r.Sender, Roles: roles, Allowlisted: true, Listed: listed, ViaChannel: channel, ChannelActs: acts},
			r.Capability, c.o.Clock(), c.offReason(ctx, b, r.Capability))
		c.svc.access.record(c.o.Clock(), b, []string{r.Sender}, roles, d)
		return d.Allowed
	})
}
