// SPDX-License-Identifier: MIT

// Package delegations keeps what a person delegated to an add-on: one
// connector binding of theirs that the add-on may write to, and one model it
// may run for them. It also keeps the actions of the messages that add-ons
// sent through a delegation, until a sender answers one and the add-on reads
// the answer.
//
// Authority: per person, shared by all frontends and the add-on owner (the
// account database), so a choice made through one frontend is read where the
// add-on runs, and a tap handled by the frontend that polls a binding is read
// by the add-on owner. Without an account database there is one local owner
// and one file. The store never falls back to a local copy when the database
// is down.
package delegations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
)

// Delegation is the choice of one person for one add-on. Binding and Model
// may each be empty. ID is random; it changes when the person clears the
// choice and makes it again, so an add-on that kept the old ID loses it.
type Delegation struct {
	ID      string `gorm:"primaryKey;size:32" json:"id"`
	UserID  string `gorm:"size:64;uniqueIndex:idx_addon_delegation_owner" json:"userId"`
	AddonID string `gorm:"size:64;uniqueIndex:idx_addon_delegation_owner" json:"addonId"`
	Binding string `gorm:"size:64" json:"binding"`
	Model   string `gorm:"size:255" json:"model"`
	// Agent is the ID of the person's saved agent that agent.run starts, and
	// AgentTools the tools that such a run may call, as the person saw them.
	// A tool that is not listed is off: one the agent gains later, and one
	// whose source or definition changed. AgentActs are the act grants the
	// agent held when the person chose; a run never holds more.
	Agent      string      `gorm:"size:64" json:"agent"`
	AgentTools []AgentTool `gorm:"serializer:json;type:text" json:"agentTools"`
	AgentActs  []string    `gorm:"serializer:json;type:text" json:"agentActs"`
	// More holds the agents after the first. The three fields above stay the
	// first one, so a record written before a person could choose several
	// reads unchanged, and an older release that reads a newer record runs
	// the first agent only. Read the agents with Agents, never from here.
	More *MoreAgents `gorm:"serializer:json;type:text" json:"moreAgents,omitempty"`
	// UpdatedAt is set by the store, not by the database layer, because More
	// is tied to it.
	UpdatedAt time.Time `gorm:"autoUpdateTime:false" json:"updatedAt"`
}

// MoreAgents are the delegated agents after the first.
type MoreAgents struct {
	// At is the UpdatedAt of the write that made the list, in Unix
	// microseconds. An older release rewrites a row without this column and
	// leaves the list behind; its UpdatedAt then differs and the list no
	// longer counts, so a choice the person replaced there never comes back.
	At     int64            `json:"at"`
	Agents []DelegatedAgent `json:"agents,omitempty"`
	// ToolNames says that the person saved the choice after being told that
	// the add-on sees the names of the tools they tick.
	ToolNames bool `json:"toolNames,omitempty"`
	// ToolCalls says that the person allows tool.call on the ticked tools
	// that only read.
	ToolCalls bool `json:"toolCalls,omitempty"`
	// Conversations says that the person allows the add-on to post back into
	// the conversations in which they use it.
	Conversations bool `json:"conversations,omitempty"`
	// Inbox says that the person allows the add-on to add notifications to
	// their inbox.
	Inbox bool `json:"inbox,omitempty"`
	// Connections are the connections of the add-on's messages, the first one
	// first, each with the purposes it carries. The first is also in Binding,
	// so an older release sends every message there.
	Connections []Connection `json:"connections,omitempty"`
	// Grants keeps the full ordered list when some grants are explicit only.
	// Older hosts see only the automatic subset in Binding and Connections.
	Grants []Connection `json:"grants,omitempty"`
	// RemindInbox and RemindConnections are the consent that the person gave
	// to the reminders only, which the host words and sends itself. They are
	// kept apart from Inbox, Connections and Binding, so that no operation of
	// the add-on reads them. See ForReminders.
	RemindInbox       bool         `json:"remindInbox,omitempty"`
	RemindConnections []Connection `json:"remindConnections,omitempty"`
	// FirstRoles are the roles of the first agent; the others carry theirs.
	FirstRoles []string `json:"firstRoles,omitempty"`
	// FirstMode and FirstExcluded are DelegatedAgent.Mode and Excluded of the
	// first agent. A release that does not know them leaves this record
	// behind, and so runs the listed tools only.
	FirstMode     string         `json:"firstMode,omitempty"`
	FirstExcluded []ExcludedTool `json:"firstExcluded,omitempty"`
	// FirstSince is DelegatedAgent.RunToolsSince of the first agent.
	FirstSince uint64 `json:"firstSince,omitempty"`
	// Places are the places that the person picked for this add-on, one entry
	// per connection with only Binding and Places set. They are kept apart
	// from Connections, so that no automatic routing, no save of the
	// connections and no older release reads them.
	Places []Connection `json:"places,omitempty"`
}

// Connection is one connection of the person that the add-on's messages go
// to, with the purposes (declared by the add-on) it carries. No purpose means
// every purpose: the single connection of a choice made before purposes
// existed.
type Connection struct {
	// Nil preserves automatic delivery for grants saved before level 38.
	Default  *bool    `json:"default,omitempty"`
	Channels []string `json:"channels,omitempty"`
	Binding  string   `json:"binding"`
	Purposes []string `json:"purposes,omitempty"`
	// Places are set only on the entries of Delegation.Places.
	Places []GrantedPlace `json:"places,omitempty"`
}

// GrantedPlace is one chat of a connection where the person lets the add-on
// post. It needs no listing on the connection, and grants no other chat.
type GrantedPlace struct {
	Chat  string `json:"chat"`
	Label string `json:"label,omitempty"`
	// Answer says who may answer the actions of a message posted there, one of
	// the Answer* values. Empty is AnswerMe.
	Answer string `json:"answer,omitempty"`
	// Nonce is random and set by the store when the place is granted. It is
	// part of the destination ID, so that the actions and queued messages of
	// a removed grant stay dead when the same chat is granted again.
	Nonce string `json:"nonce,omitempty"`
	// Receives says that the person added the place on the add-on's page or
	// in a chat, so it also gets the messages that name no destination. A
	// place that the add-on asked for is the add-on's to use by name.
	Receives bool `json:"receives,omitempty"`
	// Saved says that the chat was a channel saved for the add-on before
	// places existed. The place keeps the IDs that channel had.
	Saved bool `json:"saved,omitempty"`
}

// Who may answer a message that was posted to a place.
const (
	// AnswerMe is a live pairing that the owner marked as their own.
	AnswerMe = "me"
	// AnswerVerified is any live pairing of the connection.
	AnswerVerified = "verified"
	// AnswerEveryone is any member of the chat.
	AnswerEveryone = "everyone"
)

// InboxPlace is the reserved Binding and Chat of the LocalAI inbox held as a
// place. It is not the consent of InboxAllowed.
const InboxPlace = "inbox"

// Places lists the places of the delegation, one entry per connection.
func (d Delegation) Places() []Connection {
	m := d.current()
	if m == nil {
		return nil
	}
	var out []Connection
	for _, c := range m.Places {
		c.Places = slices.Clone(c.Places)
		out = append(out, c)
	}
	return out
}

// Place returns the granted place that has the destination ID.
func (d Delegation) Place(destinationID string) (binding string, p GrantedPlace, ok bool) {
	for _, c := range d.Places() {
		for _, p := range c.Places {
			if _, id := d.PlaceSelectors(c.Binding, p); id == destinationID {
				return c.Binding, p, true
			}
		}
	}
	return "", GrantedPlace{}, false
}

// PlaceSelectors are the IDs by which the add-on names a place: the one of
// its entry in the list of connections, and the one of the destination. They
// differ from those of the connection itself, so a place never stands for its
// notification chat, and they stay while the delegation does. A place that was
// a saved channel keeps the IDs that channel had, which the add-on may have
// stored. A selector is never authority to send.
func (d Delegation) PlaceSelectors(binding string, p GrantedPlace) (connectionID, destinationID string) {
	if p.Saved {
		return d.selector(binding), d.selector("channel\x00" + binding + "\x00" + p.Chat)
	}
	return d.selector("places\x00" + binding + "\x00" + p.Chat), d.selector("place\x00" + binding + "\x00" + p.Chat + "\x00" + p.Nonce)
}

// ReceiveSelector is the ID of the entry that shows a saved channel as a
// default destination: its own entry keeps the ID of the connection.
func (d Delegation) ReceiveSelector(binding string, p GrantedPlace) string {
	return d.selector("receive\x00" + binding + "\x00" + p.Chat + "\x00" + p.Nonce)
}

func (d Delegation) selector(s string) string {
	sum := sha256.Sum256([]byte(d.ID + "\x00" + s))
	return hex.EncodeToString(sum[:16])
}

// PlaceAt is the place that a message names by these IDs. Without a
// destination ID only the own entry of a place that receives names it, for an
// add-on that knows connections and no destinations.
func (d Delegation) PlaceAt(connectionID, destinationID string) (binding string, p GrantedPlace, ok bool) {
	for _, c := range d.Places() {
		for _, p := range c.Places {
			connection, destination := d.PlaceSelectors(c.Binding, p)
			own := connection
			if p.Saved {
				own = d.ReceiveSelector(c.Binding, p)
			}
			switch {
			case destinationID == "" && p.Receives && connectionID == own,
				destinationID == destination && (connectionID == connection || connectionID == own):
				return c.Binding, p, true
			}
		}
	}
	return "", GrantedPlace{}, false
}

func (c Connection) Automatic() bool { return c.Default == nil || *c.Default }

// Carries says whether the connection takes the messages of a purpose. A
// message without a purpose is carried by a connection without purposes.
func (c Connection) Carries(purpose string) bool {
	return len(c.Purposes) == 0 || slices.Contains(c.Purposes, purpose)
}

// current is More when it belongs to the record as it is.
func (d Delegation) current() *MoreAgents {
	if d.More == nil || d.More.At != d.UpdatedAt.UnixMicro() {
		return nil
	}
	return d.More
}

// ToolNamesShown reports whether the add-on may be told the names of the
// ticked tools.
func (d Delegation) ToolNamesShown() bool {
	m := d.current()
	return d.Agent != "" && m != nil && m.ToolNames
}

// SetOption changes how a choice of agents is stored.
type SetOption func(*setOptions)

type setOptions struct {
	toolNames, toolCalls, conversations, inbox bool
	// connections replaces the connections when set is true.
	connections []Connection
	setConns    bool
	// The consent to reminders only.
	remindInbox bool
	remind      []Connection
	// places is never set by a SetOption: only ChangePlaces writes it.
	places []Connection
}

func (o setOptions) zero() bool {
	return !o.toolNames && !o.toolCalls && !o.conversations && !o.inbox && len(o.connections) == 0 && !o.remindInbox && len(o.remind) == 0 && len(o.places) == 0
}

// WithConnections records the connections of the messages with their
// purposes, the first one first. The caller also stores the first binding with
// Put, so an older release keeps sending there.
func WithConnections(list []Connection) SetOption {
	return func(o *setOptions) { o.connections, o.setConns = slices.Clone(list), true }
}

// ShowToolNames records that the person agreed that the add-on sees the names
// of the tools they ticked.
func ShowToolNames() SetOption { return func(o *setOptions) { o.toolNames = true } }

// AllowToolCalls records that the person agreed that the add-on runs the
// ticked reading tools itself.
func AllowToolCalls() SetOption { return func(o *setOptions) { o.toolCalls = true } }

// AllowConversations records that the person agreed that the add-on posts
// into the conversations in which they use it.
func AllowConversations() SetOption { return func(o *setOptions) { o.conversations = true } }

// AllowInbox records that the person agreed that the add-on adds
// notifications to their inbox.
func AllowInbox() SetOption { return func(o *setOptions) { o.inbox = true } }

// RemindInbox records that the person agreed to get reminders in their inbox,
// and to nothing that the add-on words itself.
func RemindInbox() SetOption { return func(o *setOptions) { o.remindInbox = true } }

// RemindThrough records the connections that the person chose for reminders
// only, the first one first. The caller stores no binding with Put.
func RemindThrough(list []Connection) SetOption {
	return func(o *setOptions) { o.remind = slices.Clone(list) }
}

// ForReminders is the delegation as the host's own reminders and the person's
// own pages read it: with the consent given to reminders only added. Never use
// it for an operation of the add-on.
func (d Delegation) ForReminders() Delegation {
	m := d.current()
	if m == nil || (!m.RemindInbox && len(m.RemindConnections) == 0) {
		return d
	}
	c := *m
	c.Inbox = c.Inbox || c.RemindInbox
	if len(c.RemindConnections) > 0 {
		c.Grants = nil
		d.Binding, c.Connections = c.RemindConnections[0].Binding, c.RemindConnections
	}
	d.More = &c
	return d
}

// RemindOnly reports whether the person agreed to the inbox, and to
// connections, for reminders only.
func (d Delegation) RemindOnly() (inbox, connections bool) {
	m := d.current()
	if m == nil {
		return false, false
	}
	return m.RemindInbox, len(m.RemindConnections) > 0
}

// InboxAllowed reports whether the add-on may use inbox.post.
func (d Delegation) InboxAllowed() bool {
	m := d.current()
	return m != nil && m.Inbox
}

// ConversationsAllowed reports whether the add-on may use conversation.post.
func (d Delegation) ConversationsAllowed() bool {
	m := d.current()
	return m != nil && m.Conversations
}

// ToolCallsAllowed reports whether the add-on may use tool.call.
func (d Delegation) ToolCallsAllowed() bool {
	m := d.current()
	return d.Agent != "" && m != nil && m.ToolCalls
}

func (d Delegation) options() setOptions {
	var o setOptions
	if m := d.current(); m != nil {
		o = setOptions{toolNames: m.ToolNames, toolCalls: m.ToolCalls, conversations: m.Conversations, inbox: m.Inbox,
			connections: d.Connections(), remindInbox: m.RemindInbox, remind: slices.Clone(m.RemindConnections), places: d.Places()}
	}
	return o
}

// Connections lists the connections of the add-on's messages, the first one
// first. A choice made before several connections existed, or rewritten by an
// older release, is its one binding with every purpose.
func (d Delegation) Connections() []Connection {
	if m := d.current(); m != nil && len(m.Grants) > 0 && FirstAutomatic(m.Grants) == d.Binding {
		return slices.Clone(m.Grants)
	}
	if m := d.current(); m != nil && len(m.Connections) > 0 && m.Connections[0].Binding == d.Binding {
		return slices.Clone(m.Connections)
	}
	if d.Binding == "" {
		return nil
	}
	return []Connection{{Binding: d.Binding}}
}

// FirstAutomatic is the binding that hosts without explicit destinations can use.
func FirstAutomatic(list []Connection) string {
	for _, c := range list {
		if c.Automatic() {
			return c.Binding
		}
	}
	return ""
}

// AgentWithRole returns the delegated agent that has the role.
func (d Delegation) AgentWithRole(role string) (DelegatedAgent, bool) {
	for _, a := range d.Agents() {
		if slices.Contains(a.Roles, role) {
			return a, true
		}
	}
	return DelegatedAgent{}, false
}

// CompareRoleHolders orders the agents that hold one of the add-on's roles
// before those that hold none, for slices.SortStableFunc. The first agent is
// what a client that reads only one gets, so it should be one with a role.
func CompareRoleHolders(a, b []string) int {
	switch {
	case (len(a) > 0) == (len(b) > 0):
		return 0
	case len(a) > 0:
		return -1
	}
	return 1
}

// ModeInherit is the DelegatedAgent.Mode of an agent whose runs have every
// tool of the agent but the excluded ones. The empty mode is the list: a run
// has the tools of Tools and no other.
const ModeInherit = "inherit"

// DelegatedAgent is one agent the person chose, with the tools its runs may
// call and the act grants it held then.
type DelegatedAgent struct {
	Agent string `json:"agent"`
	// Tools are the tools the person allowed, as they saw them: what a run
	// has in the list mode, and what tool.call may run in both modes.
	Tools []AgentTool `json:"tools"`
	Acts  []string    `json:"acts"`
	// Mode is "" or ModeInherit.
	Mode string `json:"mode,omitempty"`
	// Excluded are the tools the person switched off.
	Excluded []ExcludedTool `json:"excluded,omitempty"`
	// RunToolsSince is the generation of the add-on since which its versions
	// took the inherit mode, as it was when the person chose the mode. A
	// version that dropped the mode in between starts a new count, so the
	// person chooses again.
	RunToolsSince uint64 `json:"runToolsSince,omitempty"`
	// Roles are the roles the add-on declares that the person gave the agent.
	Roles []string `json:"roles,omitempty"`
}

// Inherits says whether the runs of the agent have the agent's own tools.
func (a DelegatedAgent) Inherits() bool { return a.Mode == ModeInherit }

// Agents lists the delegated agents, the first one first.
func (d Delegation) Agents() []DelegatedAgent {
	if d.Agent == "" {
		return nil
	}
	out := []DelegatedAgent{{Agent: d.Agent, Tools: d.AgentTools, Acts: d.AgentActs}}
	if m := d.current(); m != nil {
		out[0].Roles = slices.Clone(m.FirstRoles)
		out[0].Mode, out[0].Excluded, out[0].RunToolsSince = m.FirstMode, slices.Clone(m.FirstExcluded), m.FirstSince
		out = append(out, m.Agents...)
	}
	return out
}

// AgentByID returns the delegated agent of that ID.
func (d Delegation) AgentByID(id string) (DelegatedAgent, bool) {
	for _, a := range d.Agents() {
		if a.Agent == id {
			return a, true
		}
	}
	return DelegatedAgent{}, false
}

// stamp is the time of a write: whole microseconds, which every database
// keeps as given.
func stamp(now time.Time) time.Time { return now.UTC().Truncate(time.Microsecond) }

// setAgents replaces the delegated agents of d at the time at. An entry
// without an agent or with one already listed is dropped.
func (d *Delegation) setAgents(list []DelegatedAgent, at time.Time, o setOptions) {
	var kept []DelegatedAgent
	seen := map[string]bool{}
	for _, a := range list {
		if a.Agent == "" || seen[a.Agent] {
			continue
		}
		seen[a.Agent] = true
		a.Tools, a.Acts = agentChoice(a.Agent, AgentChoice{Tools: a.Tools, Acts: a.Acts})
		a.Roles = uniq(slices.Clone(a.Roles))
		if len(a.Roles) == 0 {
			a.Roles = nil
		}
		if a.Mode != ModeInherit {
			a.Mode = ""
		}
		a.Excluded = sortExcluded(a.Excluded)
		kept = append(kept, a)
	}
	d.Agent, d.More, d.UpdatedAt = "", nil, at
	d.AgentTools, d.AgentActs = []AgentTool{}, []string{}
	var rest []DelegatedAgent
	var firstRoles []string
	var firstExcluded []ExcludedTool
	var firstSince uint64
	var firstMode string
	if len(kept) > 0 {
		d.Agent, d.AgentTools, d.AgentActs = kept[0].Agent, kept[0].Tools, kept[0].Acts
		firstRoles, firstMode, firstExcluded, firstSince = kept[0].Roles, kept[0].Mode, kept[0].Excluded, kept[0].RunToolsSince
		if len(kept) > 1 {
			rest = kept[1:]
		}
	}
	// A consent can stand without an agent (conversations), so it is kept also
	// when the list is empty.
	if len(rest) > 0 || len(firstRoles) > 0 || firstMode != "" || len(firstExcluded) > 0 || firstSince != 0 || !o.zero() {
		d.More = &MoreAgents{At: at.UnixMicro(), Agents: rest, ToolNames: o.toolNames, ToolCalls: o.toolCalls, Conversations: o.conversations, Inbox: o.inbox,
			Connections: o.connections, RemindInbox: o.remindInbox, RemindConnections: o.remind, FirstRoles: firstRoles, FirstMode: firstMode, FirstExcluded: firstExcluded, FirstSince: firstSince, Places: o.places}
		if slices.ContainsFunc(o.connections, func(c Connection) bool { return !c.Automatic() }) {
			d.More.Grants = o.connections
			d.More.Connections = slices.DeleteFunc(slices.Clone(o.connections), func(c Connection) bool { return !c.Automatic() })
		}
	}
}

// touch moves d to the time at and keeps its agents.
func (d *Delegation) touch(at time.Time) { d.setAgents(d.Agents(), at, d.options()) }

// choose is setAgents with the options of a choice. Without WithConnections
// the connections are those of the binding alone: a choice is a whole one.
func (d *Delegation) choose(list []DelegatedAgent, at time.Time, opts []SetOption) {
	o := setOptions{places: d.Places()}
	for _, f := range opts {
		f(&o)
	}
	if !o.setConns || len(o.connections) == 0 || FirstAutomatic(o.connections) != d.Binding && o.connections[0].Binding != d.Binding {
		o.connections = nil
	} else {
		d.Binding = FirstAutomatic(o.connections)
	}
	d.setAgents(list, at, o)
}

// changePlaces replaces the places of d and keeps everything else.
func (d *Delegation) changePlaces(at time.Time, change func([]Connection) ([]Connection, error)) error {
	o := d.options()
	before := d.Places()
	places, err := change(d.Places())
	if err != nil {
		return err
	}
	for i := range places {
		places[i].Places = slices.Clone(places[i].Places)
		for j := range places[i].Places {
			if p := &places[i].Places[j]; p.Nonce == "" {
				p.Nonce = random(10)
				p.Saved = slices.ContainsFunc(o.connections, func(c Connection) bool {
					return c.Binding == places[i].Binding && slices.Contains(c.Channels, p.Chat)
				})
			}
		}
	}
	// A saved channel that is removed as a place is removed as a channel too,
	// or it would go on receiving what names it.
	for _, was := range before {
		for _, p := range was.Places {
			if p.Saved && !slices.ContainsFunc(places, func(c Connection) bool {
				return c.Binding == was.Binding && slices.ContainsFunc(c.Places, func(q GrantedPlace) bool { return q.Chat == p.Chat })
			}) {
				o.dropChannel(was.Binding, p.Chat)
			}
		}
	}
	o.places = places
	d.setAgents(d.Agents(), at, o)
	return nil
}

// removeChannel takes one saved channel off the connection of binding and
// keeps everything else. It reports whether there was one.
func (d *Delegation) removeChannel(at time.Time, binding, channel string) bool {
	o := d.options()
	found := o.dropChannel(binding, channel)
	if found {
		d.setAgents(d.Agents(), at, o)
	}
	return found
}

func (o *setOptions) dropChannel(binding, channel string) (found bool) {
	for i, c := range o.connections {
		if c.Binding == binding && slices.Contains(c.Channels, channel) {
			o.connections[i].Channels = slices.DeleteFunc(slices.Clone(c.Channels), func(id string) bool { return id == channel })
			found = true
		}
	}
	return found
}

// AgentTool is a tool the person allowed: its name, who serves it and a
// digest of its definition.
type AgentTool struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Hash   string `json:"hash"`
}

// AgentChoice is what the person allowed for the runs of the agent.
type AgentChoice struct {
	Tools []AgentTool
	Acts  []string
}

func (Delegation) TableName() string { return "addon_delegations" }

// Action is one action of a message an add-on sent. The actions of one
// message share Notification, and one answer consumes them all. The answered
// one gets Via and the sender. The add-on reads it until it acknowledges it
// (DeliveredAt). Word is the reply that answers it on a kind without buttons:
// the label and the code of the message. It is empty on a kind with buttons.
type Action struct {
	// Route pins a notification action to its original grant for later checks.
	// Older actions and conversation messages have no route.
	Route          *NotificationRoute `gorm:"serializer:json"`
	Token          string             `gorm:"primaryKey;size:40"`
	Notification   string             `gorm:"size:40;index"`
	AddonID        string             `gorm:"size:64;index"`
	Delegation     string             `gorm:"size:32"`
	UserID         string             `gorm:"size:64"`
	Binding        string             `gorm:"size:64;index:idx_addon_action_chat"`
	Chat           string             `gorm:"size:255;index:idx_addon_action_chat"`
	Thread         string             `gorm:"size:255"`
	Action         string             `gorm:"size:32"`
	Label          string             `gorm:"size:160"`
	Word           string             `gorm:"size:160"`
	CreatedAt      time.Time
	ExpiresAt      time.Time `gorm:"index"`
	ConsumedAt     *time.Time
	Via            string `gorm:"size:16"`
	SenderID       string `gorm:"size:255"`
	SenderName     string `gorm:"size:255"`
	SenderUsername string `gorm:"size:255"`
	// SenderOwner is nil for an answer stored before the host kept it.
	SenderOwner *bool
	DeliveredAt *time.Time
	// Conversation and HostChat are set on the actions of a message posted
	// into a conversation: the handle the add-on knows, and the chat ID. In a
	// chat of the web UI there is no connection, so Binding and Chat are
	// empty.
	Conversation string `gorm:"size:32"`
	HostChat     string `gorm:"size:64;index"`
}

type NotificationRoute struct {
	ConnectionID, DestinationID, Purpose, ResourceID string
	AgentID, Kind                                    string
	// Place says that the message went to a granted place, whose Answer
	// decides who may answer it.
	Place bool
}

func (Action) TableName() string { return "addon_notify_actions" }

// Conversation is a chat of the person in which they used a tool of the
// add-on. The add-on knows it only by Handle, which is random, and a record
// exists only because the host made it during such a use: an add-on can name
// no other chat.
type Conversation struct {
	Handle     string    `gorm:"primaryKey;size:32" json:"handle"`
	Delegation string    `gorm:"size:32;uniqueIndex:idx_addon_conversation" json:"delegation"`
	ChatID     string    `gorm:"size:64;uniqueIndex:idx_addon_conversation" json:"chatId"`
	AddonID    string    `gorm:"size:64;index" json:"addonId"`
	UserID     string    `gorm:"size:64;index" json:"userId"`
	CreatedAt  time.Time `json:"createdAt"`
}

func (Conversation) TableName() string { return "addon_conversations" }

func newConversation(d Delegation, chatID string, now time.Time) Conversation {
	return Conversation{Handle: "cnv_" + random(13)[:20], Delegation: d.ID, ChatID: chatID, AddonID: d.AddonID, UserID: d.UserID, CreatedAt: now.UTC()}
}

// Sender is who answered an action.
type Sender struct {
	ID, Name, Username string
	// Owner says that the account of the delegation answered.
	Owner bool
}

// Errors of the store.
var (
	// ErrUnavailable means the store could not answer.
	ErrUnavailable = errors.New("delegations are unavailable")
	// ErrNotFound means there is no such record.
	ErrNotFound = errors.New("no such delegation")
)

// Store keeps the delegations and the actions. Every method is safe for
// concurrent use; the gorm store is also safe across processes.
type Store interface {
	// Get returns the delegation of a person for an add-on.
	Get(ctx context.Context, userID, addonID string) (Delegation, bool, error)
	// ByID returns a delegation by its ID.
	ByID(ctx context.Context, id string) (Delegation, bool, error)
	// Put sets the binding and the model of the person's delegation for the
	// add-on, and keeps its ID when one exists.
	Put(ctx context.Context, userID, addonID, binding, model string, now time.Time) (Delegation, error)
	// SetAgents replaces the agents of the person's delegation for the
	// add-on, each with the tools its runs may call, creates the delegation
	// when none exists, and keeps its ID, binding and model. An empty list
	// clears them.
	SetAgents(ctx context.Context, userID, addonID string, agents []DelegatedAgent, now time.Time, opts ...SetOption) (Delegation, error)
	// SetAgent is SetAgents for one agent; an empty agent clears them.
	SetAgent(ctx context.Context, userID, addonID, agent string, choice AgentChoice, now time.Time) (Delegation, error)
	// Conversation returns the record of the chat for the delegation, and
	// makes it on the first use.
	Conversation(ctx context.Context, d Delegation, chatID string, now time.Time) (Conversation, error)
	// ConversationByHandle returns a record.
	ConversationByHandle(ctx context.Context, handle string) (Conversation, bool, error)
	// DeleteConversation removes one record, such as of a deleted chat.
	DeleteConversation(ctx context.Context, handle string) error
	// DeleteConversations removes every record of a delegation, when the
	// person takes the consent back.
	DeleteConversations(ctx context.Context, delegationID string) error
	// ChangePlaces replaces the places of the person's delegation for the
	// add-on with what change returns, and creates the delegation when a place
	// is added and there is none. It is the only writer of the places. Only a
	// request of the person may lead here: never a host operation of an
	// add-on, a tool or a model.
	ChangePlaces(ctx context.Context, userID, addonID string, now time.Time, change func([]Connection) ([]Connection, error)) (Delegation, error)
	// RemoveChannel takes one channel saved before places existed off the
	// delegation. It succeeds when there is none.
	RemoveChannel(ctx context.Context, userID, addonID, binding, channel string, now time.Time) error
	// RecordDelivery keeps how the last message to a granted place went. It
	// does nothing for a destination that is not granted now.
	RecordDelivery(ctx context.Context, userID, addonID, destinationID string, v Delivery) error
	// RecordTest keeps how a test message to the chat of a binding went. For
	// a granted place it is its last delivery; for any other it becomes one
	// when the place is granted. The caller must have checked that the person
	// can list the place.
	RecordTest(ctx context.Context, userID, addonID, binding, chat string, v Delivery) error
	// Deliveries are the last deliveries of the granted places, by
	// destination ID, and the tests of places not granted yet under keys
	// that are no destination ID.
	Deliveries(ctx context.Context, userID, addonID string) (map[string]Delivery, error)
	// Delete removes it, with its conversations and deliveries. Deleting
	// nothing is not an error.
	Delete(ctx context.Context, userID, addonID string) error
	// AddActions stores the actions of one message.
	AddActions(ctx context.Context, actions []Action) error
	// ActionByToken returns one action.
	ActionByToken(ctx context.Context, token string) (Action, bool, error)
	// LatestByWord returns the action, among the unanswered and unexpired
	// actions sent to this chat of the binding, whose word is word, from the
	// newest message that has one.
	LatestByWord(ctx context.Context, binding, chat, word string, now time.Time) (Action, bool, error)
	// Consume marks the message of the action answered, and the action as
	// the answer. It is false when the message was answered already or the
	// action expired: only one answer counts, whichever frontend took it.
	Consume(ctx context.Context, token string, s Sender, via string, now time.Time) (bool, error)
	// Pending returns the answered actions of an add-on that it has not
	// acknowledged, oldest first. It changes nothing: an answer is returned
	// again until the add-on acknowledges it, so a read that never reached
	// the add-on loses nothing.
	Pending(ctx context.Context, addonID string, limit int) ([]Action, error)
	// Ack marks the answers of these messages of the add-on as read. A
	// message of another add-on, or one with no answer, is skipped.
	Ack(ctx context.Context, addonID string, notifications []string, now time.Time) error
	// DeleteNotification removes the actions of one message, such as one the
	// connection could not take.
	DeleteNotification(ctx context.Context, notification string) error
	// DeleteNotificationOn removes the actions of one copy of a message: the
	// one sent to the binding. The copies on other connections keep theirs.
	DeleteNotificationOn(ctx context.Context, notification, binding string) error
	// Addons lists the add-ons that have a delegation or an action.
	Addons(ctx context.Context) ([]string, error)
	// DeleteAddon removes the delegations, the conversations and the actions of an add-on, for
	// an uninstall: a package installed later under the same ID gets none.
	DeleteAddon(ctx context.Context, addonID string) error
	// Sweep removes the actions that nobody chose a day after they expired,
	// the acknowledged answers a day after, and an answer nobody acknowledged
	// a week after it was given.
	Sweep(ctx context.Context, now time.Time) error
}

// sweepAfter is how long an expired action stays, so that a late tap gets
// "no longer available" instead of silence.
const sweepAfter = 24 * time.Hour

// unreadAfter is how long an answer the add-on never acknowledged stays.
const unreadAfter = 7 * 24 * time.Hour

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.ToLower(b32.EncodeToString(b))
}

// NewID returns a new delegation ID: "dlg_" and 20 base32 letters.
func NewID() string { return "dlg_" + random(13)[:20] }

// NewToken returns a new random token for an action or a message.
func NewToken() string { return random(15) }

// uniq sorts ids and drops repeats.
func uniq(ids []string) []string {
	slices.Sort(ids)
	return slices.Compact(ids)
}

// codeAlphabet leaves out the letters and digits that look alike.
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// NewCode returns the reply code of a message: four characters that a person
// types after the label, as for the host's own confirmations.
func NewCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	return string(b)
}

// agentChoice is the stored choice: tools sorted by name, one per name,
// grants sorted without repeats, and both empty without an agent.
func agentChoice(agent string, c AgentChoice) ([]AgentTool, []string) {
	if agent == "" {
		return []AgentTool{}, []string{}
	}
	tools := slices.Clone(c.Tools)
	slices.SortStableFunc(tools, func(a, b AgentTool) int { return strings.Compare(a.Name, b.Name) })
	tools = slices.CompactFunc(tools, func(a, b AgentTool) bool { return a.Name == b.Name })
	if tools == nil {
		tools = []AgentTool{}
	}
	return tools, uniq(append([]string{}, c.Acts...))
}
