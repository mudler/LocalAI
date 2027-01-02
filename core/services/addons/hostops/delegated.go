// SPDX-License-Identifier: MIT
package hostops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"golang.org/x/sync/singleflight"
)

// The features a delegation owner must hold, checked at each call: the
// connector features for a message and its answers. model.chat goes through
// the chat route, which checks its own feature, model list and quota.
const featureConnectors = "connectors"

// Bounds of the delegated operations.
const (
	// NotifyPerHour is how many messages one delegation may send in an hour.
	// The binding's own outbox limit applies on top.
	NotifyPerHour = 30
	chatTimeout   = 5 * time.Minute
	actionsPoll   = 500 * time.Millisecond
)

// NotifyBinding is a connector binding as the delegated operations need it.
type NotifyBinding struct {
	// Channels contains only approved choices on this binding.
	Channels              []connectors.Channel
	NotifyLabel           string
	ID, Owner, Kind, Name string
	// NotifyChat is the chat that messages go to: the one the person set, or
	// the one the host took without a doubt (NotifySource says which: "set",
	// "paired" or "allowed"). Empty when there is none.
	NotifyChat, NotifySource string
	Enabled                  bool
	// Buttons is set when the kind shows actions as buttons.
	Buttons bool
	// AgentID is the saved agent that answers on the connection. Empty when
	// the connection has none.
	AgentID string
	// Place says that NotifyChat is a place the person granted to the add-on,
	// which needs no listing on the connection.
	Place bool
	// records are the destination IDs of the places whose last delivery the
	// copy to this chat is, and destination that of the place itself.
	records     []string
	destination string
}

// NoNotifyChatText is the refusal of a connection that has no chat for
// notifications and no single chat that the host can take. It says where the
// person fixes it.
const NoNotifyChatText = "the chosen connection has no chat for notifications: the person opens the connection and sets \"Send my reminders and notices to\", or pairs their own chat"

// NotifyPost is one message to send.
type NotifyPost struct {
	// Check revalidates a targeted message and its files before delivery.
	Check   func(context.Context) bool
	Binding NotifyBinding
	Text    string
	// Actions carry the host's IDs (contract.DelegatedActionsPrefix and a
	// token) and the add-on's labels. A kind without buttons gets the words.
	Actions []contract.MessageAction
	// Code is the reply code of the message on a kind without buttons: the
	// person answers with a label and this code, such as "Publish K7Q2", so
	// an ordinary message to the agent is never taken for an answer.
	Code string
	// Notification is the ID of the message. The poster removes its
	// actions (Store.DeleteNotification) when a queued message fails.
	Notification string
	// Files are sent after the text, each a staged copy of this message. A
	// copy that Post reports as sending is the sender's, which deletes it
	// once sent or given up; the host deletes the others when Post returns. A
	// Post that fails takes none, unless the error is ErrOutcomeUnknown.
	Files []connectors.OutboundFile
	// Report is set on a message to a place. The sender calls it with how the
	// message went, also later for one that waited in a queue.
	Report func(delegations.Delivery)
	// Shared says that another copy of the message goes on the same binding,
	// to another chat: a failure of this one must not take its actions.
	Shared bool
}

// DelegatedHost is what the delegated operations need from the host. Every
// function is asked at each call, so a change of the owner, the binding or
// the grant applies to the next one.
type DelegatedHost struct {
	Store delegations.Store
	// ResourceAllowed checks the active grant on this add-on's resource.
	ResourceAllowed func(owner, addonID, resourceID string) bool
	// Principal maps the actor of a live request to the owner name that
	// delegations and bindings use. "" is nobody.
	Principal func(contract.Actor) string
	// Allowed says whether the owner of a delegation may still use a feature
	// now: an account that was disabled or lost the feature stops at once.
	Allowed func(ctx context.Context, owner, feature string) bool
	// Binding reads a binding. ErrNotFound when there is none.
	Binding func(ctx context.Context, id string) (NotifyBinding, error)
	// Post sends a message. It reports queued when the binding waits for its
	// own limit, and what became of each of p.Files, in their order.
	Post func(ctx context.Context, p NotifyPost) (queued bool, files []contract.MessageFileResult, err error)
	// DataDir is the data directory of an add-on, where the files of its
	// messages come from. Nil refuses a message with files.
	DataDir func(addonID string) string
	// Stage copies a file under a new key, and Discard deletes a copy. Over
	// max bytes Stage returns workspace.ErrTooLarge. Without both, or with
	// ErrNoFileStore, the files are contract.FileReasonUnavailable.
	Stage   func(ctx context.Context, r io.Reader, max int64) (key string, size int64, err error)
	Discard func(ctx context.Context, key string) error
	// Chat runs one chat completion as the owner with the body of an
	// OpenAI-compatible request and returns the response body. Nil, or
	// ChatOff set, refuses model.chat with ChatOff.
	Chat    func(ctx context.Context, owner string, body []byte) ([]byte, error)
	ChatOff string
	// Agents runs the delegated agents. Nil, or AgentsOff set, refuses
	// agent.run and agent.result with AgentsOff.
	Agents    AgentRunner
	AgentsOff string
	// RunLimits gives how many agent runs one delegation may start in an
	// hour and have at once. It is asked at each start. Nil keeps
	// AgentRunsPerHour and AgentRunsAtOnce.
	RunLimits func() (perHour, atOnce int)
	// CallTool runs one reading tool of a delegated agent for tool.call, after
	// checking that the person ticked it and that it only reads. Nil refuses
	// the operation, as AgentsOff does.
	CallTool func(ctx context.Context, owner string, in ToolCall) (ToolOutcome, error)
	// ToolLimits gives how many tool calls one delegation may make in an hour
	// and have at once. It is asked at each call.
	ToolLimits func() (perHour, atOnce int)
	// Conversations serves conversation.get and conversation.post. Nil refuses
	// them. ConversationsOff, when set, says why this process serves neither.
	Conversations    ConversationHost
	ConversationsOff string
	// Inbox takes the notifications of inbox.post. Nil refuses it.
	Inbox Inbox
	// Addon reads the host's record of an enabled add-on, for inbox.post.
	Addon func(ctx context.Context, addonID string) (AddonFacts, bool, error)
	// MayUse says whether the owner of a delegation may still use the add-on.
	MayUse func(ctx context.Context, owner, addonID string) error
	// Done, when closed, stops the watch of the runs that are going.
	Done <-chan struct{}
	Now  func() time.Time
	// opening lets a test change a file between its check and its open.
	opening func()

	mu    sync.Mutex
	sent  map[string][]time.Time
	runs  agentRuns
	tools toolCalls
	// posts counts the notifications of inbox.post.
	posts hourly
	// listing shares the reading of the tools of one delegation.
	listing singleflight.Group
}

func (h *DelegatedHost) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// errNoDelegation is what an add-on hears for any delegation it may not use:
// none, another add-on's, another person's, a removed one. It cannot tell
// them apart, so it learns nothing about records that are not its own.
var errNoDelegation = fmt.Errorf("%w: no delegation of the person for this add-on", errNotAllowed)

// resolve finds the delegation of a call. With a live request of a person,
// the ID may be left out (the person's own) and, when given, must be the
// person's. In the background the ID is required.
func (h *DelegatedHost) resolve(ctx context.Context, c Call, id string) (delegations.Delegation, error) {
	actor := ""
	if c.Actor != (contract.Actor{}) {
		if h.Principal != nil {
			actor = h.Principal(c.Actor)
		}
		if actor == "" {
			return delegations.Delegation{}, errNoDelegation
		}
	}
	var (
		d   delegations.Delegation
		ok  bool
		err error
	)
	switch {
	case id != "":
		d, ok, err = h.Store.ByID(ctx, id)
	case actor != "":
		d, ok, err = h.Store.Get(ctx, actor, c.AddonID)
	default:
		return delegations.Delegation{}, fmt.Errorf("%w: delegation is required in a background call", ErrBadRequest)
	}
	if err != nil {
		return delegations.Delegation{}, err
	}
	if !ok || d.AddonID != c.AddonID || (actor != "" && d.UserID != actor) {
		return delegations.Delegation{}, errNoDelegation
	}
	return d, nil
}

// declared is what the manifest of the add-on declares now, or nothing when
// the host cannot read it.
func (h *DelegatedHost) declared(ctx context.Context, addonID string) AddonFacts {
	if h.Addon == nil {
		return AddonFacts{}
	}
	f, ok, err := h.Addon(ctx, addonID)
	if err != nil || !ok {
		return AddonFacts{}
	}
	return f
}

// declaredOnly keeps the stored names that the add-on still declares, so a
// version that dropped a role or a purpose is not told of it. A list without
// names stays empty: every purpose.
func declaredOnly(stored, declared []string) []string {
	out := []string{}
	for _, n := range stored {
		if slices.Contains(declared, n) {
			out = append(out, n)
		}
	}
	return out
}

// binding reads the delegated binding and checks that it is still the
// owner's and usable for a message.
func (h *DelegatedHost) binding(ctx context.Context, d delegations.Delegation) (NotifyBinding, error) {
	if d.Binding == "" {
		return NotifyBinding{}, &refusal{"the person chose no connection for this add-on"}
	}
	return h.bindingOf(ctx, d, d.Binding)
}

// bindingOf reads one connection of the delegation and checks that it is still
// the owner's.
func (h *DelegatedHost) bindingOf(ctx context.Context, d delegations.Delegation, id string) (NotifyBinding, error) {
	b, err := h.Binding(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && b.Owner != d.UserID) {
		// A binding that was removed, or that is no longer the owner's, is
		// no delegation at all.
		return NotifyBinding{}, errNoDelegation
	}
	if err != nil {
		return NotifyBinding{}, err
	}
	return b, nil
}

func (h *DelegatedHost) owner(ctx context.Context, d delegations.Delegation, feature string) error {
	if h.Allowed != nil && !h.Allowed(ctx, d.UserID, feature) {
		return errNoDelegation
	}
	return nil
}

// RegisterDelegated registers the delegated operations over h.
func RegisterDelegated(b *Broker, h *DelegatedHost) error {
	if h == nil || h.Store == nil || h.Binding == nil || h.Post == nil {
		return errors.New("the delegated operations need a store, bindings and a sender")
	}
	h.sent = map[string][]time.Time{}
	h.runs = agentRuns{started: map[string][]time.Time{}, admitting: map[string]*admitLock{}}
	h.tools = toolCalls{started: map[string][]time.Time{}, running: map[string]int{}}
	for _, s := range []Spec{
		{Op: contract.DelegationGetOp, Scope: ScopeDelegated, Timeout: toolsWait + 10*time.Second, Handler: h.get},
		{Op: contract.ConnectorNotifyOp, Scope: ScopeDelegated, Timeout: messageTimeout, Handler: h.notify},
		{Op: contract.ConnectorActionsOp, Scope: ScopeDelegated, Timeout: time.Duration(contract.MaxActionsWait+10) * time.Second, Handler: h.actions},
		{Op: contract.ModelChatOp, Scope: ScopeDelegated, Timeout: chatTimeout, Handler: h.chat},
		{Op: contract.AgentRunOp, Scope: ScopeDelegated, Timeout: time.Duration(contract.MaxAgentWait+10) * time.Second, Handler: h.agentRun},
		{Op: contract.AgentResultOp, Scope: ScopeDelegated, Timeout: time.Duration(contract.MaxAgentWait+10) * time.Second, Handler: h.agentResult},
		{Op: contract.ConversationGetOp, Scope: ScopeDelegated, Handler: h.conversationGet},
		{Op: contract.ConversationPostOp, Scope: ScopeDelegated, Timeout: messageTimeout, Handler: h.conversationPost},
		{Op: contract.InboxPostOp, Scope: ScopeDelegated, Handler: h.inboxPost},
		{Op: contract.ToolCallOp, Scope: ScopeDelegated, Timeout: toolCallTimeout, Handler: h.toolCall},
	} {
		if err := b.Register(s); err != nil {
			return err
		}
	}
	return nil
}

func decodeStrict(raw json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%w: arguments", ErrBadRequest)
	}
	return nil
}

func (h *DelegatedHost) get(ctx context.Context, c Call) (json.RawMessage, error) {
	if c.Actor == (contract.Actor{}) {
		return nil, fmt.Errorf("%w: delegation.get needs a live request of a person", ErrBadRequest)
	}
	if err := decodeStrict(c.Arguments, &struct{}{}); err != nil {
		return nil, err
	}
	// An empty list, not an absent one: it tells the add-on that this host
	// takes agent IDs.
	view := contract.DelegationView{NotificationDestinations: true, Agents: []contract.DelegationAgentRef{}, ToolCalls: new(bool), Conversations: new(bool), Inbox: new(bool),
		ChatExport: new(bool), MessageFiles: new(bool),
		Connections: []contract.DelegationConnection{}}
	*view.MessageFiles = true
	view.RunsPerHour, view.RunsAtOnce = h.runLimits()
	// Of the add-on, not of the delegation: told also when there is none.
	*view.ChatExport = c.holdsOp(contract.WorkspaceExportChatOp)
	d, err := h.resolve(ctx, c, "")
	if errors.Is(err, errNoDelegation) {
		return json.Marshal(view)
	}
	if err != nil {
		return nil, err
	}
	view.Delegation, view.Model = d.ID, d.Model
	*view.ToolCalls = d.ToolCallsAllowed()
	*view.Conversations = d.ConversationsAllowed()
	*view.Inbox = d.InboxAllowed()
	grants := d.Connections()
	mayConnect := h.owner(ctx, d, featureConnectors) == nil
	if !mayConnect {
		grants = nil
	}
	if len(grants) > 0 && d.Binding != "" {
		if b, err := h.binding(ctx, d); err == nil {
			view.Binding = &contract.DelegationBinding{Kind: b.Kind, Name: b.Name, Buttons: b.Buttons}
		}
	}
	facts := h.declared(ctx, c.AddonID)

	for i, conn := range grants {
		purposes := declaredOnly(conn.Purposes, facts.Purposes)
		// A connection whose purposes the add-on no longer declares takes
		// no message: it is not listed, rather than read as one for every
		// purpose. The first takes the messages without a purpose.
		if i > 0 && len(conn.Purposes) > 0 && len(purposes) == 0 {
			continue
		}
		b, err := h.bindingOf(ctx, d, conn.Binding)
		if err != nil {
			continue
		}
		v, err := h.connectionView(ctx, d, conn, b, purposes, facts.FeatureLevel)
		if err != nil {
			return nil, err
		}
		view.Connections = append(view.Connections, v)
	}
	h.addPlaces(ctx, &view, d, mayConnect, facts.Purposes)
	if h.Agents != nil {
		for _, a := range d.Agents() {
			name, ok, err := h.Agents.AgentName(ctx, d.UserID, a.Agent)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			ref := contract.DelegationAgentRef{ID: a.Agent, Name: name}
			if lim, ok := h.Agents.(AgentLimiter); ok {
				// The limit the owner set on the agent; absent when none.
				if n, err := lim.AgentRunsAtOnce(ctx, d.UserID, a.Agent); err == nil && n > 0 {
					ref.RunsAtOnce = n
				}
			}
			if sc, ok := h.Agents.(AgentScoper); ok && facts.FeatureLevel >= contract.AgentScopeFeatureLevel {
				// Only the limit of the calling add-on, never of another, and
				// only for an add-on that declares the level: an older one
				// sees the reply as before. A failure to ask is not "no
				// limit": it is told as it is.
				lim, err := sc.AgentLimit(ctx, d.UserID, a.Agent, c.AddonID)
				if err != nil {
					return nil, err
				}
				// A list that cannot be a limit is an error, never a ref
				// with no limit: the add-on would read it as every resource.
				if !contract.ValidAgentLimit(lim) {
					return nil, contract.ErrAgentLimitInvalid
				}
				ref.Limit = lim
			}
			if roles := declaredOnly(a.Roles, facts.Roles); len(roles) > 0 {
				ref.Roles = roles
			}
			view.Agents = append(view.Agents, ref)
		}
		slices.SortStableFunc(view.Agents, func(a, b contract.DelegationAgentRef) int {
			return delegations.CompareRoleHolders(a.Roles, b.Roles)
		})
		if len(view.Agents) > 0 {
			first, _ := d.AgentByID(view.Agents[0].ID)
			view.Agent = &contract.DelegationAgent{Name: view.Agents[0].Name, Tools: len(first.Tools)}
		}
		h.addTools(ctx, d, view.Agents)
		// The stored list of an agent whose runs follow its tools is not what
		// a run has: count what was read instead.
		if len(view.Agents) > 0 {
			if first, _ := d.AgentByID(view.Agents[0].ID); first.Inherits() && facts.RunTools && view.Agents[0].Tools != nil {
				view.Agent.Tools = len(view.Agents[0].Tools)
			}
		}
	}
	return json.Marshal(view)
}

// addPlaces lists the granted places, each apart from its connection: with its
// own ID and, when the person added it, as a default destination. A place
// carries every purpose. No chat ID is told. A place that was a saved channel
// is listed under the ID of the connection, as the channel was.
func (h *DelegatedHost) addPlaces(ctx context.Context, view *contract.DelegationView, d delegations.Delegation, mayConnect bool, declared []string) {
	// A resource narrows the defaults to the connections that list it: the
	// places the person added must not drop out with the others.
	var resources []string
	for _, c := range view.Connections {
		for _, r := range c.DefaultResources {
			if !slices.Contains(resources, r) {
				resources = append(resources, r)
			}
		}
	}
	entry := func(connectionID string, b NotifyBinding, receives bool) contract.DelegationConnection {
		return contract.DelegationConnection{ConnectionID: connectionID, Default: new(receives), Kind: b.Kind, Name: b.Name,
			Buttons: b.Buttons, Purposes: append([]string{}, declared...)}
	}
	for _, conn := range d.Places() {
		var b NotifyBinding
		if conn.Binding == delegations.InboxPlace {
			if h.Inbox == nil {
				continue
			}
			b = NotifyBinding{Kind: delegations.InboxPlace, Name: inboxPlaceName, Enabled: true}
		} else {
			if !mayConnect {
				continue
			}
			var err error
			if b, err = h.bindingOf(ctx, d, conn.Binding); err != nil {
				continue
			}
		}
		for i, p := range conn.Places {
			name := p.Label
			switch {
			case conn.Binding == delegations.InboxPlace:
				name = inboxPlaceName
			case name == "" || name == p.Chat:
				name = fmt.Sprintf("Place %d", i+1)
			}
			connectionID, destinationID := d.PlaceSelectors(conn.Binding, p)
			dest := contract.NotificationDestination{DestinationID: destinationID, Name: name}
			receives := p.Receives && b.Enabled
			asDefault := func(v *contract.DelegationConnection) {
				v.DefaultDestinationID, v.DefaultDestinationName = destinationID, name
				v.DefaultResources = resources
			}
			if p.Saved {
				at := slices.IndexFunc(view.Connections, func(c contract.DelegationConnection) bool { return c.ConnectionID == connectionID })
				if at < 0 {
					at = len(view.Connections)
					view.Connections = append(view.Connections, entry(connectionID, b, false))
				}
				if v := &view.Connections[at]; b.Enabled && !slices.ContainsFunc(v.Destinations, func(x contract.NotificationDestination) bool { return x.DestinationID == destinationID }) {
					v.Destinations = append(v.Destinations, dest)
				}
				if receives {
					v := entry(d.ReceiveSelector(conn.Binding, p), b, true)
					asDefault(&v)
					view.Connections = append(view.Connections, v)
				}
				continue
			}
			v := entry(connectionID, b, p.Receives)
			if b.Enabled {
				v.Destinations = []contract.NotificationDestination{dest}
			}
			if receives {
				asDefault(&v)
			}
			view.Connections = append(view.Connections, v)
		}
	}
}

const inboxPlaceName = "LocalAI notifications"

// holdsInboxPlace says whether the message names the inbox as a granted place.
func holdsInboxPlace(d delegations.Delegation, r delegations.NotificationRoute) bool {
	binding, _, ok := d.PlaceAt(r.ConnectionID, r.DestinationID)
	return ok && binding == delegations.InboxPlace
}

// receivingInbox is the destination ID of the inbox place that the person
// added, or "".
func receivingInbox(d delegations.Delegation) string {
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			if conn.Binding == delegations.InboxPlace && p.Receives {
				_, id := d.PlaceSelectors(conn.Binding, p)
				return id
			}
		}
	}
	return ""
}

// placeTarget is the one chat of a granted place, or why it cannot take a
// message. It never gives another chat.
func (h *DelegatedHost) placeTarget(ctx context.Context, d delegations.Delegation, binding string, p delegations.GrantedPlace) (NotifyBinding, error) {
	if err := h.owner(ctx, d, featureConnectors); err != nil {
		return NotifyBinding{}, err
	}
	b, err := h.bindingOf(ctx, d, binding)
	if err != nil {
		return NotifyBinding{}, err
	}
	if !b.Enabled {
		return NotifyBinding{}, &refusal{"the chosen connection is turned off"}
	}
	_, b.destination = d.PlaceSelectors(binding, p)
	b.NotifyChat, b.NotifyLabel, b.Place = p.Chat, "", true
	b.records = []string{b.destination}
	return b, nil
}

// connectionView returns selectors only for chats available now. The
// underlying channel and agent identifiers stay on the host.
func (h *DelegatedHost) connectionView(ctx context.Context, d delegations.Delegation, conn delegations.Connection, b NotifyBinding, purposes []string, level uint64) (contract.DelegationConnection, error) {
	v := contract.DelegationConnection{
		ConnectionID: notifyConnectionID(d, conn.Binding),
		Default:      new(conn.Automatic()), Kind: b.Kind, Name: b.Name, Buttons: b.Buttons, Purposes: purposes,
	}
	if !b.Enabled {
		return v, nil
	}
	for _, ch := range b.Channels {
		if !ch.Approved || ch.ID == "" || !slices.Contains(conn.Channels, ch.ID) {
			continue
		}
		name := connectors.ChannelName(ch.Label)
		if ch.Label == "" || ch.Label == ch.ID {
			name = fmt.Sprintf("Channel %d", len(v.Destinations)+1)
		}
		v.Destinations = append(v.Destinations, contract.NotificationDestination{DestinationID: channelID(d, b, ch.ID), Name: name})
	}
	if b.NotifyChat == "" {
		return v, nil
	}
	v.DefaultDestinationID = defaultDestinationID(d, b)
	v.DefaultDestinationName = b.NotifyLabel
	sc, ok := h.Agents.(AgentScoper)
	if !ok || !conn.Automatic() || b.AgentID == "" || level < contract.AgentScopeFeatureLevel || h.ResourceAllowed == nil {
		return v, nil
	}
	lim, err := sc.AgentLimit(ctx, d.UserID, b.AgentID, d.AddonID)
	if err != nil || lim == nil {
		return v, err
	}
	if !contract.ValidAgentLimit(lim) {
		return v, contract.ErrAgentLimitInvalid
	}
	// A connection's agent need not itself be delegated. Expose only
	// matching resources the caller already has access to on this add-on.
	for _, e := range lim.Resources {
		if h.ResourceAllowed(d.UserID, d.AddonID, e.ResourceID) {
			v.DefaultResources = append(v.DefaultResources, e.ResourceID)
		}
	}
	return v, nil
}

// toolsWait bounds the reading of the tools of all the agents of one
// delegation, which may have to ask MCP servers. toolsGrace lets a reading
// that stopped at toolsWait still hand over what it read. Tests shorten both.
var (
	toolsWait  = 15 * time.Second
	toolsGrace = time.Second
)

// addTools tells the add-on the tools of each agent, once the person agreed
// to it and while they may run agents. An agent whose tools cannot be read
// keeps a nil list: unknown.
//
// The add-on decides how often delegation.get is called, and a connect to an
// MCP server does not stop with the context of the call. So one delegation has
// one reading at a time, which the other calls wait for, and no call waits for
// it longer than the bound.
func (h *DelegatedHost) addTools(ctx context.Context, d delegations.Delegation, agents []contract.DelegationAgentRef) {
	if len(agents) == 0 || !d.ToolNamesShown() || h.owner(ctx, d, featureAgents) != nil {
		return
	}
	ids := make([]string, len(agents))
	for i, a := range agents {
		ids[i] = a.ID
	}
	// A new choice does not wait for the reading of the one it replaced.
	key := d.ID + "/" + strconv.FormatInt(d.UpdatedAt.UnixMicro(), 10)
	wait := time.NewTimer(toolsWait + toolsGrace)
	defer wait.Stop()
	reading := h.listing.DoChan(key, func() (any, error) {
		return h.readTools(context.WithoutCancel(ctx), d, ids), nil
	})
	select {
	case r := <-reading:
		read, _ := r.Val.(map[string][]contract.DelegationTool)
		for i := range agents {
			agents[i].Tools = read[agents[i].ID]
		}
	case <-wait.C:
	case <-ctx.Done():
	}
}

// readTools reads the tools of the agents until toolsWait ends. An agent that
// is not in the result is unknown.
func (h *DelegatedHost) readTools(ctx context.Context, d delegations.Delegation, ids []string) map[string][]contract.DelegationTool {
	ctx, cancel := context.WithTimeout(ctx, toolsWait)
	defer cancel()
	out := map[string][]contract.DelegationTool{}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		tools, err := h.Agents.Tools(ctx, d.UserID, d.ID, id)
		if err != nil {
			xlog.Warn("the tools of a delegated agent could not be read", "addon", d.AddonID, "error", err)
			continue
		}
		if tools == nil {
			tools = []contract.DelegationTool{}
		}
		out[id] = tools
	}
	return out
}

// allow counts one message of the delegation against NotifyPerHour. The
// window lives on this process: only the process that runs the add-on gets
// its calls.
func (h *DelegatedHost) allow(id string, now time.Time) bool {
	return h.allowN(id, now, 1)
}

// allowN counts n messages at once, all or none.
func (h *DelegatedHost) allowN(id string, now time.Time, n int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.sent[id][:0]
	for _, t := range h.sent[id] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	if len(kept)+n > NotifyPerHour {
		h.sent[id] = kept
		return false
	}
	for range n {
		kept = append(kept, now)
	}
	h.sent[id] = kept
	return true
}

func (h *DelegatedHost) notify(ctx context.Context, c Call) (json.RawMessage, error) {
	// Only omission requests automatic routing. An explicit null or empty
	// string must never turn a targeted message into a broadcast.
	var args struct {
		contract.NotifyRequest
		ConnectionID  json.RawMessage `json:"connectionId"`
		DestinationID json.RawMessage `json:"destinationId"`
		DefaultIDs    json.RawMessage `json:"defaultDestinationIds"`
	}
	if err := decodeStrict(c.Arguments, &args); err != nil {
		return nil, err
	}
	req := args.NotifyRequest
	if args.ConnectionID != nil && (json.Unmarshal(args.ConnectionID, &req.ConnectionID) != nil || req.ConnectionID == "") {
		return nil, fmt.Errorf("%w: connectionId", ErrBadRequest)
	}
	if args.DestinationID != nil && (json.Unmarshal(args.DestinationID, &req.DestinationID) != nil || req.DestinationID == "") {
		return nil, fmt.Errorf("%w: destinationId", ErrBadRequest)
	}
	if args.DefaultIDs != nil && (json.Unmarshal(args.DefaultIDs, &req.DefaultDestinationIDs) != nil || req.DefaultDestinationIDs == nil) {
		return nil, fmt.Errorf("%w: defaultDestinationIds", ErrBadRequest)
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	if req.Purpose != "" && !slices.Contains(h.declared(ctx, c.AddonID).Purposes, req.Purpose) {
		return nil, fmt.Errorf("%w: purpose is not one of the add-on's notifyPurposes", ErrBadRequest)
	}
	if req.ResourceID != "" && h.ResourceAllowed != nil && !h.ResourceAllowed(d.UserID, c.AddonID, req.ResourceID) {
		return nil, errNoDelegation
	}
	files, err := h.openMessageFiles(c.AddonID, req.Files)
	if err != nil {
		return nil, err
	}
	defer files.close()
	now := h.now()
	route := delegations.NotificationRoute{ConnectionID: req.ConnectionID, DestinationID: req.DestinationID, Purpose: req.Purpose, ResourceID: req.ResourceID}
	if holdsInboxPlace(d, route) {
		if h.Inbox == nil || c.Privacy.Incognito() || h.MayUse == nil || h.MayUse(ctx, d.UserID, c.AddonID) != nil {
			return nil, &refusal{"the inbox is unavailable"}
		}
		if !h.allow(d.ID, now) {
			return nil, &refusal{fmt.Sprintf("at most %d messages an hour", NotifyPerHour)}
		}
		out, err := h.notifyInbox(ctx, c, d, req.Text, len(req.Actions) > 0, files)
		v := delegations.Delivery{At: now, OK: err == nil}
		if err != nil {
			v.Reason = "failed"
		}
		h.recordDelivery(ctx, c, d, req.DestinationID, v)
		return out, err
	}
	// place is the destination ID when the message names a granted place,
	// whose last delivery the host keeps.
	place := ""
	if binding, p, ok := d.PlaceAt(req.ConnectionID, req.DestinationID); ok {
		_, place = d.PlaceSelectors(binding, p)
	}
	targets, why := h.notifyTargets(ctx, c.AddonID, d, route)
	ids := req.DefaultDestinationIDs
	chosen := func(id string) bool { return ids == nil || slices.Contains(*ids, id) }
	// The inbox place that the person added takes a copy of what names no
	// destination.
	inbox := ""
	if id := receivingInbox(d); id != "" && req.ConnectionID == "" && chosen(id) && h.Inbox != nil && !c.Privacy.Incognito() &&
		h.MayUse != nil && h.MayUse(ctx, d.UserID, c.AddonID) == nil {
		inbox = id
	}
	if ids != nil {
		targets = slices.DeleteFunc(targets, func(b NotifyBinding) bool {
			if b.Place {
				return !chosen(b.destination)
			}
			return !chosen(defaultDestinationID(d, b))
		})
		if len(*ids) == 0 {
			why = &refusal{"no default destination was selected"}
		} else if len(targets) == 0 && inbox == "" {
			return nil, &refusal{"the selected default destinations are no longer available"}
		}
	}
	if req.ConnectionID == "" {
		h.recordUnreached(ctx, c, d, targets, chosen, now)
	}
	targets = oneEachChat(targets)
	if len(targets) == 0 {
		// Nothing can carry the message: the person's inbox takes it when
		// they allowed it, else the add-on hears why.
		if inbox != "" || req.ConnectionID == "" && h.inboxFallback(ctx, c, d) {
			if !h.allow(d.ID, now) {
				return nil, &refusal{fmt.Sprintf("at most %d messages an hour", NotifyPerHour)}
			}
			out, err := h.notifyInbox(ctx, c, d, req.Text, len(req.Actions) > 0, files)
			if inbox != "" {
				h.recordInbox(ctx, c, d, inbox, now, err)
			}
			return out, err
		}
		if place != "" {
			h.recordUnavailable(ctx, c, d, place, now, why)
		}
		return nil, why
	}
	// Each connection that gets a copy counts: a message sent to three
	// connections is three of the person's messages.
	if !h.allowN(d.ID, now, len(targets)) {
		return nil, &refusal{fmt.Sprintf("at most %d messages an hour", NotifyPerHour)}
	}
	// Every copy is made before the first message goes.
	if err := files.stage(ctx, h, c, len(targets)); err != nil {
		return nil, err
	}
	text := files.text(req.Text)
	notification := delegations.NewToken()
	code := ""
	var rows []delegations.Action
	posts := make([]NotifyPost, 0, len(targets))
	for i, b := range targets {
		post := NotifyPost{Binding: b, Text: text, Notification: notification, Files: files.forSend(i)}
		copyRoute := route
		copyRoute.AgentID, copyRoute.Kind, copyRoute.Place = b.AgentID, b.Kind, b.Place
		records := b.records
		if place != "" {
			records = []string{place}
		}
		if len(records) > 0 {
			post.Report = func(v delegations.Delivery) {
				for _, id := range records {
					h.recordDelivery(ctx, c, d, id, v)
				}
			}
		}
		post.Shared = slices.ContainsFunc(targets[:i], func(x NotifyBinding) bool { return x.ID == b.ID }) ||
			slices.ContainsFunc(targets[i+1:], func(x NotifyBinding) bool { return x.ID == b.ID })
		if b.Place {
			// The answer and the delayed copies are checked against the place.
			copyRoute.ConnectionID, _ = d.PlaceSelectors(b.ID, placeOf(d, b.destination))
			copyRoute.DestinationID = b.destination
		}
		grant := delegations.Action{Delegation: d.ID, AddonID: c.AddonID, UserID: d.UserID, Binding: b.ID, Chat: b.NotifyChat, Route: &copyRoute}
		post.Check = func(ctx context.Context) bool { return h.NotificationAllowed(ctx, grant) }
		if len(req.Actions) > 0 {
			if !b.Buttons {
				if code == "" {
					code = delegations.NewCode()
				}
				post.Code = code
			}
			// One message, one answer: every copy shares the notification, so
			// the first answer on any connection takes them all.
			mine := actionRows(c.AddonID, d, notification, post.Code, grant, req.Actions, req.ExpiresInSeconds, now)
			for _, r := range mine {
				post.Actions = append(post.Actions, contract.MessageAction{ID: contract.DelegatedActionsPrefix + r.Token, Label: r.Label})
			}
			rows = append(rows, mine...)
		}
		posts = append(posts, post)
	}
	if len(rows) > 0 {
		if err := h.addActions(ctx, rows, now); err != nil {
			return nil, err
		}
	}
	sent, queuedAny := 0, false
	var lastErr error
	for i, post := range posts {
		queued, outcomes, err := h.Post(ctx, post)
		if err != nil {
			files.failed(i, err)
			lastErr = err
			if len(post.Actions) > 0 && len(posts) > 1 && !post.Shared {
				if derr := h.Store.DeleteNotificationOn(ctx, notification, post.Binding.ID); derr != nil {
					xlog.Warn("add-on actions: could not remove the actions of a copy that was not sent", "error", derr)
				}
			}
			xlog.Warn("add-on notification: a connection did not take the message", "addon", c.AddonID, "binding", post.Binding.ID, "error", err)
			continue
		}
		sent++
		queuedAny = queuedAny || queued
		files.took(i, outcomes)
	}
	if sent == 0 {
		h.dropActions(ctx, notification, len(rows))
		return nil, lastErr
	}
	if inbox != "" {
		// A copy beside the chats: its failure does not fail the message.
		h.recordInbox(ctx, c, d, inbox, now, h.inboxCopy(ctx, c, d, req.Text))
	}
	xlog.Info("add-on notification sent", "addon", c.AddonID, "connections", sent, "actions", len(req.Actions), "queued", queuedAny)
	res := contract.NotifyResult{Delegation: d.ID, Notification: notification, Queued: queuedAny, Buttons: targets[0].Buttons, Files: files.results}
	if req.ConnectionID != "" || req.Purpose != "" || len(targets) > 1 {
		res.Connections = sent
	}
	return json.Marshal(res)
}

// oneEachChat drops a copy to a chat that another copy goes to already: a
// place the person added can also be the chat of a default connection, which
// comes first and keeps its own rules. The dropped one's deliveries are those
// of the kept copy.
func oneEachChat(targets []NotifyBinding) []NotifyBinding {
	out := targets[:0]
	for _, b := range targets {
		i := slices.IndexFunc(out, func(x NotifyBinding) bool { return x.ID == b.ID && x.NotifyChat == b.NotifyChat })
		if i < 0 {
			out = append(out, b)
			continue
		}
		out[i].records = append(out[i].records, b.records...)
	}
	return out
}

func placeOf(d delegations.Delegation, destination string) delegations.GrantedPlace {
	_, p, _ := d.Place(destination)
	return p
}

// recordUnreached records why a place that receives got no copy of a message
// that names no destination.
func (h *DelegatedHost) recordUnreached(ctx context.Context, c Call, d delegations.Delegation, targets []NotifyBinding, chosen func(string) bool, now time.Time) {
	for _, conn := range d.Places() {
		if conn.Binding == delegations.InboxPlace {
			continue
		}
		for _, p := range conn.Places {
			_, id := d.PlaceSelectors(conn.Binding, p)
			if !p.Receives || !chosen(id) || slices.ContainsFunc(targets, func(b NotifyBinding) bool { return b.destination == id }) {
				continue
			}
			if _, err := h.placeTarget(ctx, d, conn.Binding, p); err != nil {
				h.recordUnavailable(ctx, c, d, id, now, err)
			}
		}
	}
}

func (h *DelegatedHost) recordInbox(ctx context.Context, c Call, d delegations.Delegation, destination string, now time.Time, err error) {
	v := delegations.Delivery{At: now, OK: err == nil}
	if err != nil {
		v.Reason = "failed"
		xlog.Warn("add-on notification: the inbox did not take the message", "addon", c.AddonID, "error", err)
	}
	h.recordDelivery(ctx, c, d, destination, v)
}

// recordDelivery keeps how a message to a granted place went. A failure to
// keep it does not fail the message. The words of a platform can quote the
// message, so a private call keeps the code alone.
func (h *DelegatedHost) recordDelivery(ctx context.Context, c Call, d delegations.Delegation, destination string, v delegations.Delivery) {
	if c.Privacy.Incognito() {
		v.Error = ""
	}
	if err := h.Store.RecordDelivery(context.WithoutCancel(ctx), d.UserID, c.AddonID, destination, v); err != nil {
		xlog.Warn("add-on notification: could not keep how a delivery went", "addon", c.AddonID, "error", err)
	}
}

// recordUnavailable records why no message could go to a place. A failure of
// the host itself says nothing of the place, so it is not recorded.
func (h *DelegatedHost) recordUnavailable(ctx context.Context, c Call, d delegations.Delegation, destination string, now time.Time, why error) {
	v := delegations.Delivery{At: now, Reason: "unavailable"}
	var r *refusal
	switch {
	case errors.As(why, &r):
		v.Error = r.message
	case errors.Is(why, errNoDelegation):
		if h.owner(ctx, d, featureConnectors) == nil {
			v.Reason = "removed"
		}
	default:
		return
	}
	h.recordDelivery(ctx, c, d, destination, v)
}

// Why a stored action of a message may not be answered now. Each one is a
// different thing for the person: ErrNotificationUnverified is a check that
// could not be made, so the answer may work a moment later; the others are
// the decision of the grant.
var (
	ErrNotificationUnverified = errors.New("the grant of the message could not be checked now")
	ErrNotificationDelegation = errors.New("the person no longer delegates the add-on")
	ErrNotificationOwner      = errors.New("the owner may no longer use the add-on")
	ErrNotificationResource   = errors.New("the resource of the message is no longer allowed")
	ErrNotificationAddonOff   = errors.New("the add-on is not enabled")
	ErrNotificationPurpose    = errors.New("the add-on no longer declares the purpose of the message")
	ErrNotificationRoute      = errors.New("the connection of the message is no longer chosen for it")
)

// NotificationAllowed rechecks a queued message, file or answer against
// the same grant, owner, agent and chat. No text or file data is retained.
func (h *DelegatedHost) NotificationAllowed(ctx context.Context, a delegations.Action) bool {
	return h.NotificationRefusal(ctx, a) == nil
}

// NotificationRefusal is NotificationAllowed with the reason: nil when the
// action may go on, else one of the ErrNotification errors. The check fails
// closed either way; the reason says whether a retry can help.
func (h *DelegatedHost) NotificationRefusal(ctx context.Context, a delegations.Action) error {
	r := a.Route
	if r == nil {
		return ErrNotificationRoute
	}
	d, ok, err := h.Store.ByID(ctx, a.Delegation)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrNotificationUnverified, err)
	case !ok || d.UserID != a.UserID || d.AddonID != a.AddonID:
		return ErrNotificationDelegation
	}
	if h.MayUse != nil && h.MayUse(ctx, d.UserID, a.AddonID) != nil {
		return ErrNotificationOwner
	}
	if r.ResourceID != "" && h.ResourceAllowed != nil && !h.ResourceAllowed(d.UserID, a.AddonID, r.ResourceID) {
		return ErrNotificationResource
	}
	if r.Purpose != "" {
		if h.Addon == nil {
			// No source of the declared purposes: none is declared.
			return ErrNotificationPurpose
		}
		f, found, err := h.Addon(ctx, a.AddonID)
		switch {
		case err != nil:
			return fmt.Errorf("%w: %w", ErrNotificationUnverified, err)
		case !found:
			return ErrNotificationAddonOff
		case !slices.Contains(f.Purposes, r.Purpose):
			return ErrNotificationPurpose
		}
	}
	targets, why := h.notifyTargets(ctx, a.AddonID, d, *r)
	if slices.ContainsFunc(targets, func(b NotifyBinding) bool {
		// A place is the grant of a chat, whichever agent the bot has now.
		return b.ID == a.Binding && b.NotifyChat == a.Chat && (r.Place || b.AgentID == r.AgentID) && b.Kind == r.Kind
	}) {
		return nil
	}
	if errors.Is(why, ErrNotificationUnverified) || (why != nil && !errors.Is(why, ErrConflict) && !errors.Is(why, errNotAllowed)) {
		return fmt.Errorf("%w: %w", ErrNotificationUnverified, why)
	}
	return ErrNotificationRoute
}

// The delegation ID is random and changes on revocation. Include it so
// the same binding has unrelated IDs in different delegations. A selector
// is never authority to send. Check it against the current list each time.
func notifyConnectionID(d delegations.Delegation, binding string) string {
	sum := sha256.Sum256([]byte(d.ID + "\x00" + binding))
	return hex.EncodeToString(sum[:16])
}

// Keep a channel grant distinct from the current default, even if they
// happen to point to the same chat. Revoking one must invalidate its ID.
func channelID(d delegations.Delegation, b NotifyBinding, chat string) string {
	return notifyConnectionID(d, "channel\x00"+b.ID+"\x00"+chat)
}
func defaultDestinationID(d delegations.Delegation, b NotifyBinding) string {
	return notifyConnectionID(d, "default\x00"+b.ID+"\x00"+b.AgentID+"\x00"+b.NotifyChat)
}

// notifyTargets are the connections that can take a message of the purpose
// now. An explicit connection must carry the purpose and allow the resource.
// Only automatic routing uses the following defaults.
//
// Without a purpose, the first connection takes the message.
// A resource narrows the choice: when the host can say what each agent may
// use, and at least one connection that is ready has an agent that lists the
// resource, only those take the message. It never adds a connection and never
// leaves the message without one: when no ready connection qualifies, the
// choice is the one made without a resource. An agent with no limit does not
// count as listing it, because it did not choose the resource.
func (h *DelegatedHost) notifyTargets(ctx context.Context, addonID string, d delegations.Delegation, r delegations.NotificationRoute) ([]NotifyBinding, error) {
	if r.ConnectionID != "" {
		// A place is the person's own choice for this add-on: neither the
		// purposes nor the agent of the connection narrow it.
		if binding, p, ok := d.PlaceAt(r.ConnectionID, r.DestinationID); ok && binding != delegations.InboxPlace {
			b, err := h.placeTarget(ctx, d, binding, p)
			if err != nil {
				return nil, err
			}
			return []NotifyBinding{b}, nil
		}
		return h.connectionTargets(ctx, addonID, d, r)
	}
	// The places the person added come on top of the connections: they are
	// never narrowed, and never take the place of one.
	out, why := h.connectionTargets(ctx, addonID, d, r)
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			if conn.Binding == delegations.InboxPlace || !p.Receives {
				continue
			}
			if b, err := h.placeTarget(ctx, d, conn.Binding, p); err == nil {
				out = append(out, b)
			} else if len(out) == 0 {
				why = err
			}
		}
	}
	return out, why
}

// connectionTargets are those of notifyTargets among the connections.
func (h *DelegatedHost) connectionTargets(ctx context.Context, addonID string, d delegations.Delegation, r delegations.NotificationRoute) ([]NotifyBinding, error) {
	purpose, resource, connectionID := r.Purpose, r.ResourceID, r.ConnectionID
	all := d.Connections()
	if len(all) > 0 {
		if err := h.owner(ctx, d, featureConnectors); err != nil {
			return nil, err
		}
	}
	if connectionID != "" {
		i := slices.IndexFunc(all, func(conn delegations.Connection) bool {
			return notifyConnectionID(d, conn.Binding) == connectionID && conn.Carries(purpose)
		})
		if i < 0 {
			return nil, &refusal{"the person did not choose this connection for this purpose"}
		}
		ready, why := h.readyTargets(ctx, d, all[i:i+1], purpose, r.DestinationID)
		if len(ready) == 0 {
			return nil, why
		}
		if agent := ready[0].AgentID; agent != "" && resource != "" {
			sc, ok := h.Agents.(AgentScoper)
			if !ok {
				return nil, &refusal{"cannot check the resources of the chosen connection"}
			}
			lim, err := sc.AgentLimit(ctx, d.UserID, agent, addonID)
			// A deleted agent can also return a nil limit. Only a live
			// agent may use the unrestricted default.
			if err == nil && lim == nil {
				if _, exists, lookupErr := h.Agents.AgentName(ctx, d.UserID, agent); lookupErr != nil || !exists {
					return nil, &refusal{"the agent of the chosen connection is unavailable"}
				}
			}
			if err != nil {
				return nil, fmt.Errorf("%w (%w)", &refusal{"cannot read the resources of the chosen connection"}, ErrNotificationUnverified)
			}
			if !contract.ValidAgentLimit(lim) || !lim.Allows(resource, false) {
				return nil, &refusal{"the chosen connection cannot take messages for this resource"}
			}
		}
		return ready, nil
	}
	all = slices.DeleteFunc(all, func(c delegations.Connection) bool { return !c.Automatic() })
	if sc, ok := h.Agents.(AgentScoper); ok && resource != "" {
		if ready, _ := h.readyTargets(ctx, d, all, purpose, ""); len(ready) > 0 {
			var listing []NotifyBinding
			for _, b := range ready {
				if b.AgentID == "" {
					continue
				}
				lim, err := sc.AgentLimit(ctx, d.UserID, b.AgentID, addonID)
				if err != nil {
					return nil, fmt.Errorf("%w (%w)", &refusal{"cannot check the resources of a default connection"}, ErrNotificationUnverified)
				}
				if !contract.ValidAgentLimit(lim) {
					return nil, &refusal{"cannot check the resources of a default connection"}
				}
				if lim != nil && lim.Allows(resource, false) {
					listing = append(listing, b)
				}
			}
			if len(listing) > 0 {
				return listing, nil
			}
		}
	}
	conns := all
	if purpose == "" && len(conns) > 1 {
		conns = conns[:1]
	}
	return h.readyTargets(ctx, d, conns, purpose, "")
}

// readyTargets loads the connections that carry the purpose and can take a
// message now, in order. why says why a connection that was left out could
// not, or that there is none.
func (h *DelegatedHost) readyTargets(ctx context.Context, d delegations.Delegation, conns []delegations.Connection, purpose, destination string) ([]NotifyBinding, error) {
	var why error = &refusal{"the person chose no connection for this add-on"}
	if purpose != "" && len(conns) > 0 {
		why = &refusal{"the person chose no connection for this purpose"}
	}
	var out []NotifyBinding
	for _, conn := range conns {
		if purpose != "" && !conn.Carries(purpose) {
			continue
		}
		b, err := h.bindingOf(ctx, d, conn.Binding)
		switch {
		case err != nil:
			why = err
		case !b.Enabled:
			why = &refusal{"the chosen connection is turned off"}
		case destination != "" && (b.NotifyChat == "" || destination != defaultDestinationID(d, b)):
			why = &refusal{"the selected destination is unavailable"}
			for _, ch := range b.Channels {
				if ch.Approved && ch.ID != "" && slices.Contains(conn.Channels, ch.ID) && channelID(d, b, ch.ID) == destination {
					b.NotifyChat = ch.ID
					out = append(out, b)
					break
				}
			}
		case b.NotifyChat == "":
			why = &refusal{NoNotifyChatText}
		default:
			out = append(out, b)
		}
	}
	return out, why
}

// inboxFallback says whether a message that no connection can take goes to
// the person's LocalAI inbox: they allowed notifications, they may still use
// the add-on, and the conversation keeps rows.
func (h *DelegatedHost) inboxFallback(ctx context.Context, c Call, d delegations.Delegation) bool {
	if h.Inbox == nil || !d.InboxAllowed() || c.Privacy.Incognito() {
		return false
	}
	return h.MayUse != nil && h.MayUse(ctx, d.UserID, c.AddonID) == nil
}

// notifyInbox puts a message in the person's inbox: its first line is the
// title and the rest the body. Actions cannot be answered there, so they are
// left out. No file goes there: the body names them.
func (h *DelegatedHost) notifyInbox(ctx context.Context, c Call, d delegations.Delegation, text string, actions bool, files *messageFiles) (json.RawMessage, error) {
	files.none(contract.FileReasonNoConnection)
	if err := h.addInbox(ctx, c, d, text, files.line(text)); err != nil {
		return nil, err
	}
	xlog.Info("add-on notification in the inbox in place of a connection", "addon", c.AddonID)
	return json.Marshal(contract.NotifyResult{Delegation: d.ID, Notification: delegations.NewToken(), Inbox: true, ActionsDropped: actions, Files: files.results})
}

// inboxCopy is the inbox row of a message that went to chats too, with any
// files there.
func (h *DelegatedHost) inboxCopy(ctx context.Context, c Call, d delegations.Delegation, text string) error {
	return h.addInbox(ctx, c, d, text, "")
}

// addInbox adds one row to the person's inbox, within its hourly bound; line
// ends its body.
func (h *DelegatedHost) addInbox(ctx context.Context, c Call, d delegations.Delegation, text, line string) error {
	if !h.posts.allow(d.ID, h.now(), InboxPostsPerHour) {
		return &refusal{fmt.Sprintf("at most %d notifications an hour", InboxPostsPerHour)}
	}
	name := h.declared(ctx, c.AddonID).Name
	if name == "" {
		name = c.AddonID
	}
	title, body := inboxParts(text)
	if line != "" {
		body = inboxBody(body, line)
	}
	_, err := h.Inbox.Add(ctx, notify.Notification{Principal: d.UserID, Origin: c.AddonID, Source: notify.SourceAddon,
		Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Title: title, Body: body,
		Code: inboxCode, Params: map[string]any{"addon": c.AddonID, "name": name}})
	return err
}

// inboxBody ends the body of an inbox row with line, cutting the body so that
// line stays.
func inboxBody(body, line string) string {
	line = cutText(line, contract.MaxInboxBody)
	room := contract.MaxInboxBody - utf8.RuneCountInString(line) - 1
	if body == "" || room < 2 {
		return line
	}
	return cutText(body, room) + "\n" + line
}

func cutText(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// inboxParts cuts a message into the title and the body of an inbox row.
func inboxParts(text string) (string, string) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	title := strings.TrimSpace(lines[0])
	body := strings.TrimSpace(strings.Join(lines[1:], "\n"))
	title = strings.ReplaceAll(title, "\t", " ")
	return cutText(title, contract.MaxInboxTitle), cutText(body, contract.MaxInboxBody)
}

// actionRows are the records of the actions of one message. to holds where the
// message goes. A place with buttons takes taps only; without buttons code is
// set and the answer is the label and the code of this message.
func actionRows(addonID string, d delegations.Delegation, notification, code string, to delegations.Action, actions []contract.MessageAction, expires int, now time.Time) []delegations.Action {
	rows := make([]delegations.Action, 0, len(actions))
	for _, a := range actions {
		r := to
		r.Token, r.Notification, r.AddonID, r.Delegation, r.UserID = delegations.NewToken(), notification, addonID, d.ID, d.UserID
		r.Action, r.Label = a.ID, a.Label
		if code != "" {
			r.Word = contract.ReplyWord(a.Label + " " + code)
		}
		r.CreatedAt, r.ExpiresAt = now.UTC(), now.UTC().Add(time.Duration(expires)*time.Second)
		rows = append(rows, r)
	}
	return rows
}

// addActions stores the actions before the message goes, so a fast tap finds
// them.
func (h *DelegatedHost) addActions(ctx context.Context, rows []delegations.Action, now time.Time) error {
	if err := h.Store.AddActions(ctx, rows); err != nil {
		return err
	}
	if err := h.Store.Sweep(ctx, now); err != nil {
		xlog.Warn("add-on actions: could not remove old actions", "error", err)
	}
	return nil
}

// dropActions removes the actions of a message nobody saw: they must not take
// an answer.
func (h *DelegatedHost) dropActions(ctx context.Context, notification string, n int) {
	if n == 0 {
		return
	}
	if err := h.Store.DeleteNotification(ctx, notification); err != nil {
		xlog.Warn("add-on actions: could not remove the actions of a message that was not sent", "error", err)
	}
}

func (h *DelegatedHost) actions(ctx context.Context, c Call) (json.RawMessage, error) {
	var req contract.ActionsRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	// The acknowledged answers go first, so they are not returned again.
	if err := h.Store.Ack(ctx, c.AddonID, req.Ack, h.now()); err != nil {
		return nil, err
	}
	deadline := h.now().Add(time.Duration(req.WaitSeconds) * time.Second)
	for {
		rows, err := h.Store.Pending(ctx, c.AddonID, req.Limit)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 || !h.now().Before(deadline) {
			out := contract.ActionsResult{Actions: make([]contract.ActionEvent, 0, len(rows))}
			for _, r := range rows {
				ev := contract.ActionEvent{Notification: r.Notification, Action: r.Action, Delegation: r.Delegation,
					Binding: contract.DelegationBinding{ID: r.Binding}, Sender: contract.ActionSender{ID: r.SenderID, Name: r.SenderName, Username: r.SenderUsername, Owner: r.SenderOwner},
					Via: r.Via, Conversation: r.Conversation}
				if r.ConsumedAt != nil {
					ev.At = r.ConsumedAt.UTC().Format(time.RFC3339)
				}
				if r.Binding == "" {
					ev.Binding = contract.DelegationBinding{}
				} else if b, err := h.Binding(ctx, r.Binding); err == nil {
					ev.Binding.Kind, ev.Binding.Name = b.Kind, b.Name
				}
				out.Actions = append(out.Actions, ev)
			}
			return json.Marshal(out)
		}
		select {
		case <-ctx.Done():
			return json.Marshal(contract.ActionsResult{Actions: []contract.ActionEvent{}})
		case <-time.After(actionsPoll):
		}
	}
}

func (h *DelegatedHost) chat(ctx context.Context, c Call) (json.RawMessage, error) {
	if h.Chat == nil || h.ChatOff != "" {
		msg := h.ChatOff
		if msg == "" {
			msg = "this server runs no models"
		}
		return nil, &refusal{msg}
	}
	var req contract.ChatRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	if d.Model == "" {
		return nil, &refusal{"the person chose no model for this add-on"}
	}
	if req.Model != "" && req.Model != d.Model {
		return nil, fmt.Errorf("%w: the model is not the one the person chose", errNotAllowed)
	}
	body := map[string]any{"model": d.Model, "messages": req.Messages, "stream": false}
	if len(req.Tools) > 0 {
		body["tools"] = req.Tools
	}
	for k, v := range map[string]json.RawMessage{"tool_choice": req.ToolChoice, "response_format": req.ResponseFormat, "stop": req.Stop} {
		if len(v) > 0 {
			body[k] = v
		}
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		body["top_p"] = *req.TopP
	}
	if req.Seed != nil {
		body["seed"] = *req.Seed
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%w: arguments", ErrBadRequest)
	}
	resp, err := h.Chat(ctx, d.UserID, raw)
	if err != nil {
		return nil, err
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message      json.RawMessage `json:"message"`
			FinishReason string          `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(resp, &out); err != nil || len(out.Choices) == 0 {
		return nil, errors.New("the model gave no answer")
	}
	xlog.Info("add-on model call", "addon", c.AddonID, "model", d.Model, "background", c.Actor == (contract.Actor{}))
	return json.Marshal(contract.ChatResult{Delegation: d.ID, Model: d.Model, Message: out.Choices[0].Message, FinishReason: out.Choices[0].FinishReason, Usage: out.Usage})
}

// ChatRefusal builds the error of Chat for a refusal of the chat route,
// which the add-on may read. status is the route's status; message is one
// line of the route's own words for a 4xx answer (the route builds it without
// a path or a secret) and is not used for a server error. loading says that
// the model is still loading.
//
//   - 400 and 422: a request the add-on can fix, bad_request with the words.
//   - 401 and 403: the person may not use the model (an account that is off,
//     a feature or model taken away), scope.
//   - 429: the person's quota or rate limit, conflict that says so.
//   - a model that is loading: conflict that says to try again.
//   - 5xx: conflict with a fixed sentence; the detail stays in the host log.
//   - any other 4xx: conflict with the words.
func ChatRefusal(status int, message string, loading bool) error {
	m := strings.TrimSpace(strings.SplitN(message, "\n", 2)[0])
	if len(m) > 200 {
		m = m[:200]
	}
	switch {
	case loading:
		return &refusal{"the model is loading; try again later"}
	case status == 400 || status == 422:
		if m == "" {
			m = "the model cannot take this request"
		}
		return fmt.Errorf("%w: %s", ErrBadRequest, m)
	case status == 401 || status == 403:
		return fmt.Errorf("%w: the person may not use the model now", errNotAllowed)
	case status == 429:
		return &refusal{"the person's quota or rate limit for the model is spent; try again later"}
	case status >= 500:
		return &refusal{"the model failed to answer"}
	}
	if m == "" {
		m = "the model refused the request"
	}
	return &refusal{m}
}

// Refusal is a conflict that tells the add-on why, in a sentence with no
// path or secret: the host refuses because of a state the person can change.
func Refusal(message string) error { return &refusal{message} }
