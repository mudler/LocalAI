package studio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/media"
	"github.com/mudler/LocalAI/core/services/studio/oauthtoken"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The sentences the bot says are keys of the host message catalog (see
// hostmsg and msg). They name no internal error.
const (
	// voiceMark starts the transcript of a voice message in the text of a
	// turn, so the agent knows that the sender spoke and did not write.
	voiceMark = "[Voice message, transcribed]"
	// transcribeTimeout bounds the transcription of one voice message.
	transcribeTimeout = 2 * time.Minute

	conflictTries   = 6
	maxMessageRunes = 8000
)

// ConnectorKind is a kind of binding that a running connector add-on serves.
type ConnectorKind = connectors.Kind

// ConnectorTransport reaches the connector add-ons. The application implements
// it over the add-on manager; a test implements it with a script.
type ConnectorTransport interface {
	// Kinds lists the kinds that running add-ons serve now. It is empty when the
	// process does not run add-ons.
	Kinds(ctx context.Context) ([]ConnectorKind, error)
	// Call sends one request to the connector route of an add-on.
	Call(ctx context.Context, scope ConnectorCallScope, req contract.ConnectorRequest) (contract.ConnectorResponse, error)
}

// ConnectorOptions configures the connector manager.
type ConnectorOptions struct {
	// Store holds bindings and the state of their loops. Required.
	Store connectors.Store
	// Transport reaches the connector add-ons. Required.
	Transport ConnectorTransport
	Clock     func() time.Time
	// LeaseWait pauses a caller that lost the refresh lease of an OAuth grant
	// before it looks for the token the winner writes. Nil sleeps for real;
	// a test passes a hook that does not.
	LeaseWait func(ctx context.Context, d time.Duration) error
	// Tick is how often the manager looks for bindings to start or stop; zero
	// means 2 seconds.
	Tick time.Duration
	// Poll is the long-poll time of a request, in seconds. Zero means no wait,
	// which only a test wants; the application sets 25.
	Poll int
	// Backoff is the first wait after an error; it doubles up to a minute. Zero
	// means one second.
	Backoff time.Duration
	// ConflictWait is how long to wait after the platform says another process
	// reads the updates of the bot; zero means 10 seconds. A new leader meets
	// this answer while the long poll of the old one is still open, so the
	// binding is only switched off after several answers in a row.
	ConflictWait time.Duration
	// RatePerMinute is how many messages one sender may send; zero means 20.
	RatePerMinute int
	// Lead says whether this frontend runs the bindings now. Nil: always.
	Lead func(ctx context.Context) bool
	// EditEvery is the shortest time between two previews (edits of the
	// working messages, or drafts) of one binding, when the kind of the
	// binding declares none; zero means one second. Platforms limit how often
	// a bot may write, and a preview counts.
	EditEvery time.Duration
	// DraftHeartbeat is how often a draft that shows nothing new is sent
	// again; zero means 25 seconds.
	DraftHeartbeat time.Duration
	// VerifyToken checks a bot token that a binding is saved with, before it
	// is stored. Nil: tokens are not checked. The application sets
	// VerifyTokenWithMe; a test that fakes no platform leaves it nil.
	VerifyToken func(ctx context.Context, b connectors.Binding, token string) error
	// Access says whether a user may use an add-on now: nil means yes,
	// connectors.ErrForbidden means no, any other error means it cannot tell.
	// A nil Access allows everything, and AnonymousPrincipal is never asked.
	Access func(ctx context.Context, principal, addonID string) error
	// FileCeiling reads the host ceiling of a connector file from the owner
	// policy, in bytes. Nil or zero: contract.DefaultFileCeilingBytes.
	FileCeiling func(ctx context.Context) (int64, error)
	// OwnerLanguage returns the interface language of an owner (a tag such as
	// "it" or "pt-BR"), or "" when the server does not know it. It is asked
	// for a connection whose reply language is auto and that holds no language
	// of its own (Binding.UILanguage). Nil: not known.
	OwnerLanguage func(ctx context.Context, owner string) string
	// PlacesTimeout bounds how long Places waits for the platform of one
	// connection to list its channels; zero means 3 seconds.
	PlacesTimeout time.Duration
	// OutboxPoll is how often a queued message looks again for room under
	// the limit of its binding; zero means one second.
	OutboxPoll time.Duration
	// OAuthDescriptor returns the OAuth descriptor that the credential slot of
	// an installed add-on declares now. Nil: this process cannot run OAuth
	// logins or refreshes, and an OAuth binding is unavailable here.
	OAuthDescriptor func(ctx context.Context, addonID string) (contract.OAuthDescriptor, error)
	// TokenClient calls the token endpoints. Nil: oauthtoken.New.
	TokenClient *oauthtoken.Client
	// TurnsOnly is set in a process that runs turns and no bindings (a chat
	// worker): Run is never called there, and the answers that senders get are
	// written by another process, which cannot see the files a turn here marks.
	// So attach_file is not offered.
	TurnsOnly bool
	// InstanceID names this process in the lease of a grant. Empty: a
	// random name.
	InstanceID string
	// Shares is the sharing policy of the bindings (see ConnectionShares).
	// Nil: no binding is shared.
	Shares ConnectionShares
	// AddonActions keeps the actions of the messages that add-ons send through
	// a delegation (connector.notify). A tap or a reply word on one of them is
	// handed to that add-on. Nil: such actions are answered as unknown.
	AddonActions delegations.Store
	// NotificationAllowed rechecks the grant of a stored notification action.
	NotificationAllowed func(context.Context, delegations.Action) bool
	// NotificationRefusal is NotificationAllowed with the reason: it returns ""
	// when the answer may go on, else a short reason for the log and whether
	// a retry may help. It is used in place of NotificationAllowed when set.
	NotificationRefusal func(context.Context, delegations.Action) (reason string, retry bool)
	// MessagingAddons lists the add-ons that owner may use and that can send
	// them messages. Nil: the chats offer no delivery tool.
	MessagingAddons func(ctx context.Context, owner string) ([]MessagingAddon, error)
	// Reminders keeps the reminders of the things that add-ons report; the
	// buttons of their messages are answered from it. Nil: they are answered
	// as gone.
	Reminders reminders.Store
	Logger    *slog.Logger
}

// Connectors runs the bindings of the chats. A message becomes a chat of the
// binding's owner with the binding's agent, through the same service as any
// chat, so the model route, the quota and the agent's grants apply.
//
// The platform's API is spoken by a connector add-on. A message reaches the
// manager by one function, Ingest: the polling loop of a pull platform feeds it
// with what the add-on's poll route answers, and a push platform's add-on calls
// it through the host operation connector.inbound. Authorization, the
// allowlist and the sender log are therefore one code path. Nothing here
// depends on the HTTP frontend, so a worker node can run the same code.
//
// State mode: shared. Bindings, offsets, the sender log and the chat of each
// sender are in the store; the polling loops run on one frontend at a time, the
// leader, and a new leader continues from the stored offset. The add-on runs on
// the process that owns the add-ons, so the loops run only where the add-on
// answers. The channels that platforms report are cached for a short time in
// each frontend: a stale or missing entry only costs one more call.
type Connectors struct {
	svc *Service
	o   ConnectorOptions
	log *slog.Logger

	// afterSettle runs in the reply after each check whether to give the chat
	// up, with the outcome. Only the specs set it.
	afterSettle func(settled bool)

	// betweenSettleReads runs in settled between its two reads of the chat.
	// Only the specs set it, to start the next turn in that gap.
	betweenSettleReads func()

	// beforeJoin runs in deliver after a message has joined a running reply
	// and before it reaches the chat. Only the specs set it, to hold a
	// message in that gap.
	beforeJoin func()

	sealMu sync.Mutex
	sealer *connectors.Sealer

	// refreshes runs one refresh per grant and version in this process; the
	// lease in the grant row does the same across processes.
	refreshes    singleflight.Group
	instance     string
	defaultToken *oauthtoken.Client
	wmu          sync.Mutex // serialises writes of bindings
	placesMu     sync.Mutex // guards placesCache
	placesCache  map[string]cachedPlaces
	// logins counts the login starts of each person in this process (see
	// allowLoginStart).
	loginMu sync.Mutex
	logins  map[string]loginWindow

	mu        sync.Mutex // guards loops and shut, and orders wg.Add before Close's Wait
	loops     map[string]bindingPoll
	held      []string
	heldKinds []ConnectorKind
	inbound   map[string]int // push calls that passed admission before a hold
	shut      bool           // Close has begun: no goroutine may be added to wg

	smu     sync.Mutex
	senders map[string]*senderState

	// chatSends counts the messages that the model of a chat in Studio wrote
	// with send_message (see sendlimit.go).
	chatSends sendLimiter

	amu2         sync.Mutex
	accountTried map[string]time.Time // by binding: when this process last asked its add-on for its account

	emu      sync.Mutex
	nextEdit map[string]time.Time // by binding: when its next edit may go

	outbox outboxes // text the host writes on its own, by binding

	lang langMemory // the last clear language of each sender and chat

	gmu   sync.Mutex
	gates []CapabilitySwitch // extra switches of a capability (see AddCapabilitySwitch)

	amu      sync.Mutex
	attached map[string][]attachMark // by chat: files that attach_file marked for the answer of the turn

	wake chan struct{}
	done chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

type senderState struct {
	active     bool
	times      []time.Time
	lastNotice time.Time
	// failures are the times of wrong pairing codes; lockedUntil ends a
	// lockout after too many.
	failures    []time.Time
	lockedUntil time.Time
	// joining counts the messages that found a reply running and are on their
	// way to the chat. The reply may not give the chat up while one is: the
	// turn it starts would have no reply to carry its answer.
	joining int
}

// NewConnectors returns the manager. It does nothing until Run or Sync is called.
func NewConnectors(svc *Service, o ConnectorOptions) (*Connectors, error) {
	if svc == nil || o.Store == nil || o.Transport == nil {
		return nil, errors.New("studio: the connector manager needs a service, a store and a transport")
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.LeaseWait == nil {
		o.LeaseWait = sleep
	}
	if o.Tick <= 0 {
		o.Tick = 2 * time.Second
	}
	if o.Backoff <= 0 {
		o.Backoff = time.Second
	}
	if o.ConflictWait <= 0 {
		o.ConflictWait = 10 * time.Second
	}
	if o.RatePerMinute <= 0 {
		o.RatePerMinute = 20
	}
	if o.EditEvery <= 0 {
		o.EditEvery = time.Second
	}
	if o.DraftHeartbeat <= 0 {
		o.DraftHeartbeat = draftHeartbeat
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.InstanceID == "" {
		o.InstanceID = newID()
	}
	return &Connectors{svc: svc, o: o, log: o.Logger, instance: o.InstanceID, defaultToken: oauthtoken.New(), logins: map[string]loginWindow{}, loops: map[string]bindingPoll{}, senders: map[string]*senderState{}, nextEdit: map[string]time.Time{},
		wake: make(chan struct{}, 1), done: make(chan struct{}), gates: []CapabilitySwitch{agentGrantSwitch(svc), toolsSwitch(svc), knowledgeSwitch(svc), resourcesSwitch(svc)}}, nil
}

// Notify asks Run to look at the bindings now.
func (c *Connectors) Notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Run starts and stops the loops of the bindings until ctx ends.
func (c *Connectors) Run(ctx context.Context) {
	tick := time.NewTicker(c.o.Tick)
	defer tick.Stop()
	defer c.stopAll()
	for {
		c.Sync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-tick.C:
		case <-c.wake:
		}
	}
}

// Close stops every loop. Replies that are being sent are given up.
func (c *Connectors) Close() {
	// Set shut under mu: a goroutine is added to wg only with mu held and shut
	// false, so no Add can run once Wait starts.
	c.mu.Lock()
	c.shut = true
	c.mu.Unlock()
	c.once.Do(func() { close(c.done) })
	c.stopAll()
	c.wg.Wait()
}

// goLocked runs fn in a goroutine that Close waits for. The caller holds c.mu.
// It reports false, and runs nothing, once Close has begun.
func (c *Connectors) goLocked(fn func()) bool {
	if c.shut {
		return false
	}
	c.wg.Go(func() {
		fn()
	})
	return true
}

// spawn is goLocked for a caller that does not hold c.mu.
func (c *Connectors) spawn(fn func()) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.goLocked(fn)
}

func (c *Connectors) closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Connectors) stopAll() {
	c.mu.Lock()
	for _, loop := range c.loops {
		loop.cancel()
	}
	c.mu.Unlock()
}

// Sync starts a loop for each enabled binding that has none, and stops the loops
// of bindings that are off or gone. A frontend that does not lead stops them all.
func (c *Connectors) Sync(ctx context.Context) {
	if c.closed() {
		return
	}
	if c.o.Lead != nil && !c.o.Lead(ctx) {
		c.stopAll()
		return
	}
	enabled, err := c.o.Store.EnabledBindings(ctx)
	if err != nil {
		c.log.Warn("studio: could not list the connector bindings", "error", err)
		return
	}
	kinds, err := c.kinds(ctx)
	if err != nil {
		c.log.Warn("studio: could not list the connector kinds", "error", err)
		return
	}
	// A loop runs only for a binding whose add-on is running and pulls.
	want := map[string]connectors.Binding{}
	for _, b := range enabled {
		// A binding without an agent has nothing to answer with: no loop.
		if b.CredentialsOnly() {
			continue
		}
		// A tool-only kind never listens, whatever an older row says.
		if k, ok := kindFor(kinds, b); ok && !k.ToolOnly && k.Delivery == contract.DeliveryPull {
			want[b.ID] = b
		}
	}
	c.mu.Lock()
	for id, loop := range c.loops {
		if _, ok := want[id]; !ok {
			loop.cancel()
		}
	}
	for id, b := range want {
		if _, ok := c.loops[id]; ok || slices.Contains(c.held, b.AddonID) {
			continue
		}
		lctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		started := c.goLocked(func() {
			defer close(done)
			defer cancel()
			c.poll(lctx, b.ID)
			c.mu.Lock()
			delete(c.loops, b.ID)
			c.mu.Unlock()
		})
		if started {
			c.loops[id] = bindingPoll{b.AddonID, cancel, done}
		} else {
			cancel()
		}
	}
	c.mu.Unlock()
}

// kindFor finds the running kind that serves a binding. A binding is served only
// by the add-on it names, so another add-on cannot take over its kind.
func kindFor(kinds []ConnectorKind, b connectors.Binding) (ConnectorKind, bool) {
	for _, k := range kinds {
		if k.ID == b.Kind && k.AddonID == b.AddonID {
			return k, true
		}
	}
	return ConnectorKind{}, false
}

// poll is the loop of one binding of a pull platform.
func (c *Connectors) poll(ctx context.Context, id string) {
	backoff := c.o.Backoff
	conflicts := 0
poll:
	for ctx.Err() == nil && !c.closed() {
		b, err := c.o.Store.GetBinding(ctx, id)
		if err != nil || !b.Enabled || b.CredentialsOnly() {
			return
		}
		// Before the token and any call of the add-on. Sync starts the loop
		// again, so it goes on once the owner may use the add-on again.
		switch err := c.addonAllowed(ctx, b.Owner, b.AddonID); {
		case errors.Is(err, connectors.ErrForbidden):
			return
		case err != nil:
			c.log.Warn("studio: could not check the add-on of a connector", "binding", id, "error", err)
			c.sleep(ctx, backoff)
			backoff = min(backoff*2, time.Minute)
			continue
		}
		token, err := c.openToken(ctx, b)
		if err != nil {
			c.disable(b, "its bot token cannot be read")
			return
		}
		// A binding whose add-on told no account yet is asked again every so often.
		b = c.learnAccount(ctx, b, token)
		offset, _, err := c.o.Store.Offset(ctx, id)
		if err != nil {
			c.log.Warn("studio: could not read a connector offset", "binding", id, "error", err)
			c.sleep(ctx, backoff)
			continue
		}
		resp, err := c.o.Transport.Call(ctx, BindingConnectorScope(b), contract.ConnectorRequest{Op: contract.ConnectorOpPoll, Kind: b.Kind, Token: token, Offset: offset, TimeoutSeconds: c.o.Poll, Options: c.optionsOf(ctx, b)})
		if err == nil && resp.Error != nil {
			err = resp.Error
		}
		var ce *contract.ConnectorError
		switch {
		case ctx.Err() != nil:
			return
		case errors.As(err, &ce) && ce.Code == contract.ConnectorUnauthorized:
			c.disable(b, "the platform refused its bot token")
			return
		case errors.As(err, &ce) && ce.Code == contract.ConnectorConflict:
			if conflicts++; conflicts >= conflictTries {
				c.disable(b, "another process reads the updates of this bot")
				return
			}
			c.sleep(ctx, c.o.ConflictWait)
			continue
		case err != nil:
			wait := backoff
			if errors.As(err, &ce) && ce.Code == contract.ConnectorRateLimited {
				wait = time.Duration(ce.RetryAfter) * time.Second
				if ce.RetryAfter == 0 {
					wait = c.o.Backoff
				}
			} else {
				backoff = min(backoff*2, time.Minute)
				c.log.Warn("studio: a connector poll failed", "binding", id, "kind", b.Kind, "error", err)
			}
			c.sleep(ctx, wait)
			continue
		}
		backoff, conflicts = c.o.Backoff, 0
		for _, u := range resp.Updates {
			if ctx.Err() != nil {
				return
			}
			// This frontend may have lost the lead while the poll was in
			// flight: the new leader reads the update again from the stored
			// offset, so handing it over here would answer it twice.
			if c.o.Lead != nil && !c.o.Lead(ctx) {
				return
			}
			// The same function as the host operation: it reads the binding
			// again, so a changed allowlist, agent or token applies, and a
			// binding that was switched off ends the loop.
			if !u.Skip {
				err := c.Ingest(ctx, b.AddonID, contract.ConnectorInbound{BindingID: id, ConnectorMessage: u})
				switch {
				case errors.Is(err, connectors.ErrForbidden):
					return
				case errors.Is(err, connectors.ErrInvalid):
					// A malformed update can never succeed: log it and move past it.
					c.log.Warn("studio: a connector update was refused", "binding", id, "kind", b.Kind, "error", err)
				case err != nil:
					// The store failed: keep the offset, so the update is read again.
					c.log.Warn("studio: could not hand over a connector update", "binding", id, "error", err)
					c.sleep(ctx, backoff)
					continue poll
				}
			}
			if err := c.o.Store.SetOffset(ctx, id, u.Cursor+1); err != nil {
				c.log.Warn("studio: could not save a connector offset", "binding", id, "error", err)
			}
		}
		// The answer names where to go on, also when it held nothing.
		if resp.NextOffset > offset && (len(resp.Updates) == 0 || resp.NextOffset > resp.Updates[len(resp.Updates)-1].Cursor+1) {
			if err := c.o.Store.SetOffset(ctx, id, resp.NextOffset); err != nil {
				c.log.Warn("studio: could not save a connector offset", "binding", id, "error", err)
			}
		}
		if len(resp.Updates) == 0 && c.o.Poll == 0 {
			c.sleep(ctx, 5*time.Millisecond)
		}
	}
}

func (c *Connectors) sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-c.done:
	case <-t.C:
	}
}

// optionsOf is the value in effect of each option that the kind of the
// binding declares: the owner's choice, or the default. A choice that the
// kind no longer offers is replaced by the default.
func (c *Connectors) optionsOf(ctx context.Context, b connectors.Binding) map[string]string {
	kinds, err := c.kinds(ctx)
	if err != nil {
		return nil
	}
	k, ok := kindFor(kinds, b)
	if !ok || len(k.Options) == 0 {
		return nil
	}
	if out, err := k.ResolveOptions(b.Options); err == nil {
		return out
	}
	out, _ := k.ResolveOptions(nil)
	return out
}

// disable switches a binding off and tells its owner why.
func (c *Connectors) disable(b connectors.Binding, why string) {
	_ = c.switchOff(b, why, false)
}

// DisableFor switches off every binding of the user that the add-on serves,
// the ones the user shares with other people too: a shared binding lends the
// user's account, which the user may no longer use through the add-on. The
// user is told for each binding. A binding that is off already stays as it is.
// Nothing switches the bindings on again when the user gets the add-on back.
func (c *Connectors) DisableFor(ctx context.Context, userID, addonID string) error {
	if userID == "" || addonID == "" {
		return errors.New("studio: switching off bindings needs a user and an add-on")
	}
	list, err := c.o.Store.ListBindings(ctx, userID)
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range list {
		// Not filtered on the Enabled of this read: switchOff reads it again
		// under the write lock, so a switch-on that wrote since is seen.
		if b.AddonID != addonID {
			continue
		}
		if err := c.switchOff(b, "your access to this add-on was removed", true); err != nil {
			errs = append(errs, err)
		}
	}
	// The poll loops of the bindings stop at the next look.
	c.Notify()
	return errors.Join(errs...)
}

// switchOff is disable that also returns the error of the store. With
// onlyChanged the owner is told only when this call switched the binding off.
func (c *Connectors) switchOff(b connectors.Binding, why string, onlyChanged bool) error {
	c.wmu.Lock()
	cur, err := c.o.Store.GetBinding(context.Background(), b.ID)
	changed := false
	if err == nil && cur.Enabled {
		cur.Enabled, cur.Updated = false, c.o.Clock().UTC()
		err = c.o.Store.PutBinding(context.Background(), cur)
		changed = err == nil
	}
	c.wmu.Unlock()
	if err != nil {
		c.log.Warn("studio: could not switch off a connector binding", "binding", b.ID, "error", err)
		return err
	}
	if onlyChanged && !changed {
		return nil
	}
	if c.svc.d.Notify != nil {
		_, _ = c.svc.d.Notify.Add(context.Background(), notify.Notification{Principal: b.Owner, Kind: notify.KindNeedsAttention, Status: notify.StatusFailed, Source: notify.SourceConnector,
			Title: b.Name + " was switched off", Body: "The connector was switched off because " + why + "."})
	}
	return nil
}

func (c *Connectors) sender(binding, id string) *senderState {
	c.smu.Lock()
	defer c.smu.Unlock()
	k := binding + "\x00" + id
	s := c.senders[k]
	if s == nil {
		s = &senderState{}
		c.senders[k] = s
	}
	return s
}

// allow applies the rate limit of a sender. It returns whether the message may
// go on and whether the sender should be told.
func (c *Connectors) allow(s *senderState) (ok, notice bool) {
	now := c.o.Clock()
	c.smu.Lock()
	defer c.smu.Unlock()
	kept := s.times[:0]
	for _, t := range s.times {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	s.times = kept
	if len(s.times) >= c.o.RatePerMinute {
		if now.Sub(s.lastNotice) >= time.Minute || s.lastNotice.IsZero() {
			s.lastNotice = now
			return false, true
		}
		return false, false
	}
	s.times = append(s.times, now)
	return true, false
}

// say sends text to the chat of a platform through the add-on. The add-on cuts
// it to the limit of the platform.
func (c *Connectors) say(b connectors.Binding, token, chat, thread, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.send(ctx, b, contract.ConnectorRequest{Op: contract.ConnectorOpSend, Token: token, Chat: chat, Thread: thread, Text: text}); err != nil {
		c.log.Warn("studio: could not send a connector message", "binding", b.ID, "kind", b.Kind, "error", err)
	}
}

// send makes one outbound call and turns an error of the platform into a Go error.
func (c *Connectors) send(ctx context.Context, b connectors.Binding, req contract.ConnectorRequest) error {
	req.Kind = b.Kind
	resp, err := c.o.Transport.Call(ctx, BindingConnectorScope(b), req)
	if err == nil && resp.Error != nil {
		err = resp.Error
	}
	return err
}

// Ingest takes one message that a connector add-on brings for a binding. It is
// the one door of inbound messages, for the polling loop and for the host
// operation connector.inbound.
//
// The authority is the stored binding: the add-on must be the one the binding
// names and the binding must be on. The message cannot choose who runs the turn,
// because it is run as the owner of the binding, and it cannot skip the
// allowlist or the sender log.
func (c *Connectors) Ingest(ctx context.Context, addonID string, in contract.ConnectorInbound) error {
	c.mu.Lock()
	if slices.Contains(c.held, addonID) {
		c.mu.Unlock()
		return connectors.ErrRecoveryHeld
	}
	if c.inbound == nil {
		c.inbound = make(map[string]int)
	}
	c.inbound[addonID]++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.inbound[addonID]--
		if c.inbound[addonID] == 0 {
			delete(c.inbound, addonID)
		}
		c.mu.Unlock()
	}()
	b, err := c.o.Store.GetBinding(ctx, in.BindingID)
	if err != nil && !errors.Is(err, connectors.ErrNotFound) {
		// A store that fails is an outage, not a refusal: the caller may retry.
		return fmt.Errorf("studio: read a connector binding: %w", err)
	}
	// A missing binding and another add-on's binding look the same to the caller.
	if err != nil || b.AddonID != addonID || addonID == "" || !b.Enabled || b.CredentialsOnly() {
		return connectors.ErrForbidden
	}
	if err := c.addonAllowed(ctx, b.Owner, b.AddonID); err != nil {
		return err
	}
	m := in.ConnectorMessage
	if m.Direct && m.Group {
		return connectors.ErrInvalid
	}
	if m.Skip {
		return nil
	}
	if m.Chat == "" || m.SenderID == "" || len(m.SenderID) > contract.MaxConnectorSender || len(m.Chat) > contract.MaxConnectorSender ||
		len(m.Thread) > contract.MaxConnectorSender || len(m.Media) > contract.MaxConnectorMedia || len(m.MediaKinds) > contract.MaxConnectorMedia {
		return connectors.ErrInvalid
	}
	// The sender log keeps the name in a column of 255 characters.
	if r := []rune(m.SenderName); len(r) > 200 {
		m.SenderName = string(r[:200])
	}
	// The add-on owns the roles of a sender; the host keeps the ones that the
	// kind declares and drops the rest.
	m.Roles = c.declaredRoles(ctx, b, m.Roles)
	token, err := c.openToken(ctx, b)
	if err != nil {
		c.disable(b, "its bot token cannot be read")
		return connectors.ErrForbidden
	}
	// A push platform has no loop that learns the account, so it is learned here.
	b = c.learnAccount(ctx, b, token)
	// Two connections of one bot get the same message: the oldest answers.
	if older, twin := c.olderTwin(ctx, b, m); twin {
		c.log.Info("studio: a connection stays silent because an older connection of the same bot answers", "binding", b.ID, "answering", older.ID, "kind", b.Kind, "message", m.MessageID)
		return nil
	}
	c.handle(ctx, b, token, m)
	return nil
}

// declaredRoles keeps the role IDs that the kind of the binding declares. A
// kind that is not running, or declares no roles, keeps none.
func (c *Connectors) declaredRoles(ctx context.Context, b connectors.Binding, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	kinds, err := c.kinds(ctx)
	if err != nil {
		return nil
	}
	k, ok := kindFor(kinds, b)
	if !ok {
		return nil
	}
	return k.FilterRoles(ids)
}

// conversation is the key of the chat that a message belongs to. A message in
// a thread of the platform belongs to the thread, so the people who write in
// one thread share one chat; any other message belongs to its sender. The key
// of a thread is a hash, so it fits the sender column of the stores and never
// equals the ID of a sender.
func conversation(m contract.ConnectorMessage) string {
	if m.Thread == "" {
		return m.SenderID
	}
	return threadKey(m.Chat, m.Thread)
}

// hashKey is a key of the chat map that fits the sender column and never
// equals the ID of a sender.
func hashKey(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return prefix + hex.EncodeToString(sum[:16])
}

func threadKey(chat, thread string) string { return hashKey("thread:", chat, thread) }

// replyKey keeps the chat of an answer message of the bot, so that a reply
// to it goes on in that chat (ConversationThread).
func replyKey(chat, msg string) string { return hashKey("reply:", chat, msg) }

// conversationOf is the key of the chat that a message belongs to, by the
// conversation mode of the binding.
func (c *Connectors) conversationOf(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage) string {
	// Only an explicit group thread overrides normal reply routing.
	if m.Group && m.Thread != "" && b.ConversationMode() == connectors.ConversationThread {
		return hashKey("topic:", m.Chat, m.Thread)
	}
	// Older connectors do not classify groups. Keep every non-direct
	// destination separate from the sender's private conversation.
	if !m.Direct && m.Thread == "" && (b.ConversationMode() == connectors.ConversationSender || b.ConversationMode() == connectors.ConversationWindow) {
		return hashKey("group:", m.Chat, m.SenderID)
	}
	switch b.ConversationMode() {
	case connectors.ConversationChat:
		if m.Thread != "" {
			return threadKey(m.Chat, m.Thread)
		}
		return hashKey("chat:", m.Chat)
	case connectors.ConversationThread:
		known := func(k string) bool {
			_, ok, err := c.o.Store.ChatOf(ctx, b.ID, k)
			return err == nil && ok
		}
		// A reply to an answer of the bot, or a thread that one starts, goes
		// on in the chat of that answer.
		for _, ref := range []string{m.ReplyTo, m.Thread} {
			if k := replyKey(m.Chat, ref); ref != "" && known(k) {
				return k
			}
		}
		// A reply to a message that started a chat goes on in it.
		if k := threadKey(m.Chat, m.ReplyTo); m.ReplyTo != "" && known(k) {
			return k
		}
		if m.Thread != "" {
			return threadKey(m.Chat, m.Thread)
		}
		if m.MessageID != "" {
			return threadKey(m.Chat, m.MessageID)
		}
		// A platform that names no message: every message is a new chat.
		return hashKey("msg:", m.Chat, m.SenderID, time.Now().String())
	}
	return conversation(m)
}

// windowEnded tells whether a message of a sender starts a new chat in the
// time window mode: the sender's previous message is WindowMinutes old or
// older. A thread of the platform keeps its chat.
func (c *Connectors) windowEnded(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage) bool {
	if b.ConversationMode() != connectors.ConversationWindow || m.Thread != "" {
		return false
	}
	senders, err := c.o.Store.Senders(ctx, b.ID, 0)
	if err != nil {
		return false
	}
	for _, s := range senders {
		if s.ID == m.SenderID {
			return c.o.Clock().Sub(s.Last) >= time.Duration(b.WindowMinutes)*time.Minute
		}
	}
	return false
}

// letsIn reports whether the allowlist of the connection lets the sender use
// the bot from the chat.
func letsIn(b connectors.Binding, senderID, username, chat string, direct bool) bool {
	return b.AcceptAny || b.Allows(senderID, username) || (!direct && b.Allows(chat, ""))
}

// handle takes one message of a sender.
func (c *Connectors) handle(ctx context.Context, b connectors.Binding, token string, m contract.ConnectorMessage) {
	if b.CredentialsOnly() {
		return // Ingest refuses it first; this keeps any other caller from answering
	}
	senderID := m.SenderID
	// A message is answered when it is direct, or names the bot in a group.
	// An entry of the allowlist names the sender or the chat: a listed group
	// lets everyone in it talk to the bot.
	allowed := (m.Direct || m.Mention) && letsIn(b, senderID, m.SenderUsername, m.Chat, m.Direct)
	name := m.SenderName
	if name == "" {
		name = m.SenderUsername
	}
	// Read before the message is recorded: the window counts from the
	// previous one.
	fresh := allowed && c.windowEnded(ctx, b, m)
	if err := c.o.Store.RecordSender(ctx, b.ID, senderID, name, allowed, c.o.Clock()); err != nil {
		c.log.Warn("studio: could not record a sender", "binding", b.ID, "error", err)
	}
	if ns, ok := c.o.Store.(connectors.SenderNoter); ok {
		note := connectors.SenderNote{Chat: m.Chat, ChatName: m.ChatName, Direct: m.Direct}
		switch {
		case allowed:
		case !m.Direct && !m.Mention:
			note.Reason = connectors.ReasonNotAddressed
		default:
			note.Reason = connectors.ReasonNotListed
		}
		if err := ns.NoteSender(ctx, b.ID, senderID, note); err != nil {
			c.log.Warn("studio: could not note a sender", "binding", b.ID, "error", err)
		}
	}
	if !m.Direct && m.Chat != "" {
		k := connectors.KnownChat{Binding: b.ID, Chat: m.Chat, Name: m.ChatName, LastSeen: c.o.Clock(),
			Accepted: letsIn(b, senderID, m.SenderUsername, m.Chat, false) || b.IsPaired(senderID, c.o.Clock())}
		if err := c.o.Store.NoteChat(ctx, k); err != nil {
			c.log.Warn("studio: could not note a chat", "binding", b.ID, "error", err)
		}
	}
	if !allowed {
		// Save for an answer that a granted place takes from anyone it names.
		c.answerPlaceAsOutsider(ctx, b, token, m)
		return // ignored: not answered, and in the sender log for the owner
	}
	c.noteLanguage(b, m)
	v := c.voice(ctx, b, senderID, m.Chat)
	say := func(text string) { c.say(b, token, m.Chat, m.Thread, text) }
	// What the host says to the sender about a message is also noted in the
	// chat of that conversation, when there is one, so the owner reads why a
	// message went unanswered.
	tell := func(key string, args ...any) {
		text := v.T(key, args...)
		say(text)
		if code, ok := hostNoteCodes[key]; ok {
			c.noteChat(ctx, b, m, code, text)
		}
	}
	st := c.sender(b.ID, senderID)
	switch ok, notice := c.allow(st); {
	case !ok && notice:
		tell("rate")
		return
	case !ok:
		return
	}
	// A pairing code is checked before any model turn and never reaches the
	// model or the log.
	if c.tryPairing(ctx, b, m, st, tell) {
		return
	}
	switch {
	case m.Unsupported && len(m.Media) == 0:
		tell("unsupported")
		return
	case utf8.RuneCountInString(m.Text) > maxMessageRunes:
		tell("too_long")
		return
	}
	if c.svc.d.Users != nil {
		owner, err := c.svc.d.Users(ctx, b.Owner)
		if err != nil {
			if errors.Is(err, ErrNoUser) {
				c.disable(b, "its owner no longer exists")
			}
			tell("unavailable")
			return
		}
		if c.svc.d.Allowed != nil && !c.svc.d.Allowed(owner, auth.FeatureConnectors) {
			tell("unavailable")
			return
		}
	}
	// The new chat command is decided here too, and the model never reads it.
	if isNewCommand(m) {
		c.newChat(ctx, b, m, tell)
		return
	}
	// "confirm 7K2Q" or "cancel 7K2Q" answers a proposal that this binding made;
	// it is decided here, before any model turn, and the model never reads it.
	if len(m.Media) == 0 && c.answerPhrase(ctx, b, m, say, v) {
		return
	}
	// A scoped agent whose folder is missing does not run, on any frontend
	// or worker: one plain reply, and the binding stays on, so it works
	// again once the folder is back.
	_, scopeErr := c.svc.agentScope(ctx, b.Owner, b.AgentID)
	if errors.Is(scopeErr, ErrAgentFolderMissing) {
		c.log.Warn("studio: a connector message was refused: the agent's folder is missing", "binding", b.ID)
		tell("no_folder")
		return
	}
	// An agent of a project that is archived, deleted or broken does not run
	// either: one plain reply, no chat, and the binding stays on, so it works
	// again when the project is restored.
	if errors.Is(scopeErr, ErrProjectUnavailable) {
		c.log.Warn("studio: a connector message was refused: the agent's project is not available", "binding", b.ID)
		tell(projectKey(scopeErr))
		return
	}
	// A paused agent takes no message: one plain reply, no chat, and the
	// binding stays on.
	if errors.Is(c.svc.refusePaused(ctx, principal(b.Owner), b.AgentID), ErrAgentPaused) {
		c.log.Debug("studio: a connector message was refused: the agent is paused", "binding", b.ID)
		tell("agent_paused")
		return
	}
	// The files are read before the chat is made: a message that cannot
	// start a turn leaves no empty chat. A sender without the right to send
	// files gets a plain refusal and no turn.
	var up []session.Upload
	if len(m.Media) > 0 {
		if d := c.Authorize(ctx, b, m, contract.CapFilesUpload); !d.Allowed {
			tell(refusalKey(b, m, d, "no_upload"))
			return
		}
		var ok bool
		if m.Text, up, ok = c.inputs(ctx, b, token, m, say, v); !ok {
			return
		}
	}
	key := c.conversationOf(ctx, b, m)
	chatID, created, err := c.chatFor(ctx, b, key, name, fresh)
	if err != nil {
		switch {
		case errors.Is(err, errAgentGone):
			c.disable(b, "its agent was deleted")
		case errors.Is(err, ErrNoModel):
			c.disable(b, "its agent has no model")
		case errors.Is(err, ErrAgentPaused):
			tell("agent_paused")
			return
		case errors.Is(err, ErrAgentFolderLimit):
			c.log.Warn("studio: a connector message exceeds the folder limit", "binding", b.ID)
			tell("folder_limit")
			return
		case errors.Is(err, ErrAgentFolderMissing):
			c.log.Warn("studio: a connector message was refused: the agent's folder is missing", "binding", b.ID)
			tell("no_folder")
			return
		case errors.Is(err, ErrProjectUnavailable):
			c.log.Warn("studio: a connector message was refused: the agent's project is not available", "binding", b.ID)
			tell(projectKey(err))
			return
		default:
			c.log.Warn("studio: could not make the chat of a sender", "binding", b.ID, "error", err)
		}
		tell("unavailable")
		return
	}
	if created && m.Group && b.IsMe(m.SenderID, c.o.Clock()) {
		// Pin only at creation. A later turn cannot redirect an existing handle.
		if err := c.o.Store.SetChat(ctx, b.ID, groupOriginKey(chatID), groupOrigin(b, m)); err != nil {
			c.log.Warn("studio: could not keep the original group of a conversation", "binding", b.ID, "error", err)
		}
	}
	c.rememberInfo(ctx, b, chatID, m)
	// One reply goroutine serves a chat; the rate limit stays the sender's.
	// The earlier messages of a thread go to the first turn of a chat that
	// the thread just started, once.
	var earlier string
	who := turnWho{Sender: c.senderFor(b, m)}
	if created {
		var st threadStats
		earlier, st, who.ThreadFrom = c.threadDirective(ctx, b, token, m)
		if earlier != "" {
			who.Thread, who.ThreadLines, who.ThreadCut = earlier, st.Lines, st.Truncated
		}
	}
	ctx = withTurnWho(ctx, who)
	// Keyed by the chat, not by the conversation: a reply from another thread
	// has another conversation key and goes on in the same chat.
	c.deliver(ctx, b, token, m, c.sender(b.ID, "\x01"+chatID), chatID, up, earlier)
}

// projectKey is the sentence for a refused project agent: the project is not
// available, or its folders changed and the owner must save the agent again.
func projectKey(err error) string {
	if errors.Is(err, ErrProjectFoldersChanged) {
		return "project_changed"
	}
	return "project_unavailable"
}

// refusalKey picks the sentence a sender reads for a refused capability, so
// the reply says why in one plain sentence and not only "not allowed": the
// channel is set to answer only, the sender is not on the list, the action
// needs a pairing, or the owner has not turned it on. fallback is the sentence
// of the feature, for a reason the sender cannot act on.
func refusalKey(b connectors.Binding, m contract.ConnectorMessage, d Decision, fallback string) string {
	switch d.Code {
	case CodeChannelNotTrusted:
		if !m.Direct && b.Allows(m.Chat, "") {
			return "refuse.channel"
		}
		return "refuse.unlisted"
	case CodeSenderNeedsPairing:
		return "refuse.pairing"
	case CodeConnectionPermissionOff, CodeAgentPermissionOff, CodeToolsSwitchOff:
		return "refuse.off"
	}
	return fallback
}

// hostNoteCodes maps the sentence keys of the host's own messages to the
// code of the note the chat keeps (session.RoleHostNote). A sentence that has
// no code here is told to the sender and not noted.
var hostNoteCodes = map[string]string{
	"unsupported":         session.HostNoteUnsupported,
	"too_long":            session.HostNoteTooLong,
	"no_upload":           session.HostNoteNoUpload,
	"rate":                session.HostNoteRate,
	"pairing.done":        session.HostNotePairing,
	"no_folder":           session.HostNoteRefused,
	"agent_paused":        session.HostNoteRefused,
	"project_unavailable": session.HostNoteRefused,
	"project_changed":     session.HostNoteRefused,
	"folder_limit":        session.HostNoteRefused,
	"no_files":            session.HostNoteRefused,
	// The reasons a capability was refused (see refusalKey): the sender read
	// one sentence, and so does the owner.
	"refuse.channel":  session.HostNoteRefused,
	"refuse.unlisted": session.HostNoteRefused,
	"refuse.pairing":  session.HostNoteRefused,
	"refuse.off":      session.HostNoteRefused,
}

// inputs turns the files of a message into what the turn gets: the uploads
// of the chat, as if the owner had attached them in the chat, and the text.
// An audio file is a voice message: the transcription model of the
// instance, the one the chats use for voice notes, makes it text, which goes
// in the text under voiceMark; the recording is not kept. The sender is told
// about a file that could not be read or was too large. It reports false when
// the message must not start a turn: nothing is left to send, or a voice
// message cannot be transcribed. A file of a kind that the binding does not
// take (see connectors.Binding.InboundMedia) is never read: the sender is
// told, and the text still goes.
func (c *Connectors) inputs(ctx context.Context, b connectors.Binding, token string, m contract.ConnectorMessage, say func(string), v hostmsg.Voice) (string, []session.Upload, bool) {
	refs, refused := c.accepted(b, m)
	if len(refused) > 0 {
		say(v.T("media.refused", "kinds", refusedKinds(v, refused)))
	}
	got, note := c.media(ctx, b, token, refs, v)
	if note != "" {
		say(note)
	}
	var (
		up       []session.Upload
		voices   []string
		filesOff bool
	)
	for _, f := range got {
		if media.IsAudio(f.Name) {
			t, refusal := c.transcribe(ctx, b, f.Name, f.body(c), v)
			if refusal != "" {
				say(refusal)
				return "", nil, false
			}
			voices = append(voices, t)
			continue
		}
		if !c.svc.d.Files.Available() {
			filesOff = true
			continue
		}
		up = append(up, session.Upload{Name: f.Name, Body: f.body(c)})
	}
	if filesOff {
		say(v.T("no_files"))
	}
	text := m.Text
	if len(voices) > 0 {
		parts := make([]string, 0, len(voices)+1)
		for _, v := range voices {
			parts = append(parts, voiceMark+"\n"+v)
		}
		if strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
		text = strings.Join(parts, "\n\n")
	}
	return text, up, len(up) > 0 || strings.TrimSpace(text) != ""
}

// accepted splits the files of a message into the references that the
// binding takes and the kinds it refused, before any file is read. A
// message whose add-on names no kind for a file (MediaKinds missing or not
// one per file) has files of an unknown kind, which only a binding that
// takes every kind reads.
func (c *Connectors) accepted(b connectors.Binding, m contract.ConnectorMessage) ([]string, []string) {
	var refs, refused []string
	for i, ref := range m.Media {
		kind := ""
		if len(m.MediaKinds) == len(m.Media) {
			kind = m.MediaKinds[i]
		}
		if !b.Accepts(kind) {
			c.log.Info("studio: a connector message carried a file of a kind the binding does not take", "binding", b.ID, "kind", b.Kind, "media", kind)
			refused = append(refused, kind)
			continue
		}
		refs = append(refs, ref)
	}
	return refs, refused
}

// refusedKinds names the media kinds of the files that a binding did not
// take, for the sentence "This bot does not accept photos." Each kind is
// named once; a file of an unknown kind is one of "other files".
func refusedKinds(v hostmsg.Voice, kinds []string) string {
	var nouns []string
	for _, k := range kinds {
		if k == "" || !hostmsg.Has("media.kind."+k) {
			k = "other"
		}
		if n := v.T("media.kind." + k); !slices.Contains(nouns, n) {
			nouns = append(nouns, n)
		}
	}
	return v.Join(nouns)
}

// transcribe makes a voice message text, through the same media service and
// model as a voice note attached in a chat, as the owner of the binding: the
// owner's model allowlist and quota apply. It returns the sentence for the
// sender when it cannot.
func (c *Connectors) transcribe(ctx context.Context, b connectors.Binding, name string, body io.Reader, v hostmsg.Voice) (string, string) {
	m := c.svc.d.Media
	if !m.CanTranscribe() {
		return "", v.T("no_listen")
	}
	tctx, cancel := context.WithTimeout(ctx, transcribeTimeout)
	defer cancel()
	t, err := m.Transcribe(tctx, principal(b.Owner), name, body)
	if t = strings.TrimSpace(t); err != nil || t == "" {
		c.log.Warn("studio: could not transcribe the voice message of a connector", "binding", b.ID, "kind", b.Kind, "error", err)
		return "", v.T("no_transcript")
	}
	return t, ""
}

// media reads the files of a message through the add-on. A file that cannot
// be read is left out, and the sentence for the sender says why: too large,
// or not read. The name of a file is made safe here too, whatever the add-on
// sent; the chat saves it in its own folder. The add-on writes each file to the
// host in chunks by a handle (see connectorxfer.go). A kind that declares no
// way to receive files gets the sender a plain sentence.
func (c *Connectors) media(ctx context.Context, b connectors.Binding, token string, refs []string, v hostmsg.Voice) ([]inboundFile, string) {
	var (
		out    []inboundFile
		note   string
		total  int64
		limits = c.FileLimits(ctx, b)
		start  = time.Now()
	)
	if limits.Receive.Bytes <= 0 {
		return nil, v.T("no_file_ability")
	}
	for _, ref := range refs {
		req := contract.ConnectorRequest{Op: contract.ConnectorOpMedia, Kind: b.Kind, Token: token, Media: ref}
		req.Transfer = &contract.ConnectorTransfer{Handle: newHandle(), MaxBytes: limits.Receive.Bytes}
		mctx, cancel := context.WithTimeout(ctx, contract.ConnectorTransferTimeout)
		resp, err := c.o.Transport.Call(mctx, BindingConnectorScope(b), req)
		cancel()
		if err == nil && resp.Error != nil {
			err = resp.Error
		}
		f, ferr := c.inboundOf(b, limits, resp, err)
		var ce *contract.ConnectorError
		switch {
		case errors.Is(ferr, errFileTooLarge) || (errors.As(err, &ce) && ce.Code == contract.ConnectorTooLarge):
			note = c.sentFileTooBig(v, limits, f.Size)
			c.auditFile(b, "in", f.Size, "too_large", limits.Receive, time.Since(start))
			continue
		case ferr != nil:
			c.log.Warn("studio: could not read the file of a connector message", "binding", b.ID, "kind", b.Kind, "error", ferr)
			if note == "" {
				note = v.T("no_file")
			}
			c.auditFile(b, "in", 0, "failed", limits.Receive, time.Since(start))
			continue
		}
		if !typeAllowed(limits.ReceiveTypes, f.MIME) {
			c.log.Warn("studio: a connector file has a type the kind does not declare", "binding", b.ID, "kind", b.Kind)
			note = v.T("file_type")
			c.auditFile(b, "in", f.Size, "type", limits.Receive, time.Since(start))
			continue
		}
		// Files of one message may not add up to more than a few times the limit.
		if total += f.Size; total > limits.Receive.Bytes*fileTurnFactor {
			note = v.T("file_total")
			c.auditFile(b, "in", f.Size, "total", limits.Receive, time.Since(start))
			continue
		}
		c.auditFile(b, "in", f.Size, "done", limits.Receive, time.Since(start))
		out = append(out, f)
	}
	return out, note
}

var errAgentGone = errors.New("the agent was deleted")

// chatFor returns the chat of a conversation (see conversationOf), making it
// when there is none, when it ran with another agent than the binding has
// now, or when fresh asks for a new one. created says that the chat is new.
func (c *Connectors) chatFor(ctx context.Context, b connectors.Binding, key, name string, fresh bool) (string, bool, error) {
	if id, ok, err := c.o.Store.ChatOf(ctx, b.ID, key); err == nil && ok && !fresh {
		if rec, err := c.svc.Get(ctx, b.Owner, id); err == nil && rec.AgentID == b.AgentID && !c.svc.chatMoved(ctx, rec) {
			c.followAgentModel(ctx, b, rec)
			return id, false, nil
		}
	}
	title := c.kindTitle(ctx, b) + " · " + name
	rec, err := c.svc.CreateAs(ctx, b.Owner, CreateInput{Title: title, AgentID: b.AgentID}, Origin{Kind: session.OriginConnector, ID: b.ID})
	if err != nil {
		if isAgentMissing(err) {
			return "", false, errAgentGone
		}
		return "", false, err
	}
	if err := c.o.Store.SetChat(ctx, b.ID, key, rec.ID); err != nil {
		return "", false, err
	}
	return rec.ID, true, nil
}

// followAgentModel gives a kept chat the model its agent has now. A chat takes
// the agent's model when it is made, so a later change of that model would not
// reach the sender's chat. A chat that is busy keeps its model until the next
// message.
func (c *Connectors) followAgentModel(ctx context.Context, b connectors.Binding, rec session.ChatRecord) {
	ag, err := c.svc.Agent(ctx, b.Owner, b.AgentID)
	if err != nil || strings.TrimSpace(ag.Model) == "" || ag.Model == rec.Model {
		return
	}
	if _, err := c.svc.Update(ctx, b.Owner, rec.ID, UpdateInput{Model: &ag.Model}); err != nil {
		c.log.Warn("studio: could not move a connector chat to the model of its agent", "binding", b.ID, "error", err)
	}
}

// deliver hands the message to the chat and makes sure that the answer goes
// back. One reply goroutine serves a conversation at a time: it sends the
// answer of each turn until the chat is idle.
func (c *Connectors) deliver(ctx context.Context, b connectors.Binding, token string, m contract.ConnectorMessage, st *senderState, chatID string, up []session.Upload, earlier string) {
	// What the sender of this message may do. The grant goes with the
	// message: the chat keeps it with the message when it waits, and the turn
	// that carries the message holds the intersection over all its messages
	// (see accessState.carried). The state of the reply is not the place for
	// it, so a message of another sender never runs under this grant.
	grant := c.grantFor(ctx, b, m)
	c.smu.Lock()
	was := st.active
	st.active = true
	if was {
		st.joining++
	}
	c.smu.Unlock()
	ctx = withTurnGrant(ctx, grant)
	if was && c.beforeJoin != nil {
		c.beforeJoin()
	}
	var events <-chan session.Event
	var cancel func()
	if !was {
		var err error
		if events, cancel, err = c.svc.Events(ctx, b.Owner, chatID); err != nil {
			c.smu.Lock()
			st.active = false
			c.smu.Unlock()
			c.clearIdle(ctx, b, chatID)
			c.say(b, token, m.Chat, m.Thread, c.voice(ctx, b, m.SenderID, m.Chat).T("unavailable"))
			return
		}
	}
	res, err := c.start(ctx, b, chatID, m.Text, up, earlier)
	if was {
		c.smu.Lock()
		st.joining--
		c.smu.Unlock()
	}
	// here says whether what runs now answers where this message was written.
	// A turn for the web page answers nowhere in the app.
	here := res.Started
	if !was && err == nil && !here && !c.svc.turnTo(principal(b.Owner), chatID).IsWebOnly() {
		chat, thread, ok := c.PlaceOf(ctx, b.ID, chatID)
		here = !ok || (chat == m.Chat && thread == m.Thread)
	}
	if err != nil {
		c.say(b, token, m.Chat, m.Thread, c.failureText(c.voice(ctx, b, m.SenderID, m.Chat), b, err))
		if was {
			return
		}
		// A message that joined meanwhile counts on this reply.
		c.smu.Lock()
		others := st.joining > 0
		if !others {
			info, terr := c.svc.Turn(ctx, b.Owner, chatID)
			others = terr == nil && info.Running
		}
		if !others {
			st.active = false
		}
		c.smu.Unlock()
		if !others {
			cancel()
			c.clearIdle(ctx, b, chatID)
			return
		}
	}
	if was {
		return
	}
	failed := err != nil
	if !c.spawn(func() {
		defer cancel()
		c.reply(b, token, m, st, chatID, events, here, failed)
	}) {
		// Closed meanwhile: give up the reply.
		cancel()
		c.smu.Lock()
		st.active = false
		c.smu.Unlock()
		c.svc.access.clear(chatID)
	}
}

// failureText is what a sender reads when a message could not start a turn.
func (c *Connectors) failureText(v hostmsg.Voice, b connectors.Binding, err error) string {
	switch {
	case errors.Is(err, ErrAgentPaused):
		return v.T("agent_paused")
	case errors.Is(err, ErrAgentFolderLimit):
		c.log.Warn("studio: a connector message exceeds the folder limit", "binding", b.ID)
		return v.T("folder_limit")
	case errors.Is(err, ErrAgentFolderMissing):
		// The folder went away between the check and the turn.
		c.log.Warn("studio: a connector message was refused: the agent's folder is missing", "binding", b.ID)
		return v.T("no_folder")
	case errors.Is(err, ErrProjectUnavailable):
		// The project went away between the check and the turn.
		c.log.Warn("studio: a connector message was refused: the agent's project is not available", "binding", b.ID)
		return v.T(projectKey(err))
	}
	return v.T("failed")
}

// clearIdle ends the grant of a chat, unless a turn runs on it.
func (c *Connectors) clearIdle(ctx context.Context, b connectors.Binding, chatID string) {
	if info, err := c.svc.Turn(ctx, b.Owner, chatID); err == nil && info.Running {
		return
	}
	c.svc.access.clear(chatID)
}

// start gives the chat the message. earlier, when set, comes with this
// message only (session.Message.Directive): the model reads it before the
// text and the transcript does not keep it. A turn that is already running
// cannot take a directive, so the message then goes without it.
func (c *Connectors) start(ctx context.Context, b connectors.Binding, chatID, text string, up []session.Upload, earlier string) (SendResult, error) {
	if earlier != "" {
		res, err := c.svc.sendWithFiles(ctx, b.Owner, chatID, text, up, earlier, nil, false)
		if !errors.Is(err, ErrCommandBusy) {
			return res, err
		}
	}
	return c.svc.SendBackground(ctx, b.Owner, chatID, text, up)
}

// messageTo stands for the message that a turn answers. The destination of the
// turn decides where everything of the turn goes; first is kept while the turn
// answers its place.
func messageTo(first contract.ConnectorMessage, to *session.Destination) contract.ConnectorMessage {
	if to == nil || (to.Chat == first.Chat && to.Thread == first.Thread) {
		return first
	}
	return contract.ConnectorMessage{Chat: to.Chat, Thread: to.Thread, Direct: to.Direct, SenderID: to.Sender}
}

// reply follows each turn of the chat and sends its answer to the destination
// of that turn. While a turn runs it shows typing and, unless the binding's
// reply mode is off, a preview of the turn: a working message that it edits,
// which the answer replaces, or in the stream mode of a direct conversation a
// draft, which the answer follows. Previews are coalesced to the pace of the
// binding's kind. The files the turn made follow the answer. here says that
// the running turn answers where first was written; when it does not, or its
// destination is not known yet, nothing shows until an event of the turn
// names it. failed says that first started no turn.
func (c *Connectors) reply(b connectors.Binding, token string, first contract.ConnectorMessage, st *senderState, chatID string, events <-chan session.Event, here, failed bool) {
	typing := time.NewTicker(typingEvery)
	defer typing.Stop()
	pace := c.livePaceOf(b)
	flush := time.NewTicker(pace.every)
	defer flush.Stop()
	var poll <-chan time.Time
	errText, outcome := "", ""
	m, since, turn := first, time.Now(), 0
	var l *liveReply
	if here {
		l = c.startLive(b, token, m, pace)
	}
	// follow moves the reply to the destination of the running turn.
	follow := func(to *session.Destination) {
		next := messageTo(first, to)
		if l != nil && (next.Chat != m.Chat || next.Thread != m.Thread) {
			c.removePreview(b, token, m, l)
			l = nil
		}
		m = next
		if l == nil {
			l = c.startLive(b, token, m, pace)
		}
	}
	// after is where the turn that ended last answered, when that was the web
	// page.
	var after *session.Destination
	// settle gives the chat up when it is idle (see settled).
	settle := func() bool {
		ok := c.settled(b, st, chatID, events, after)
		if c.afterSettle != nil {
			c.afterSettle(ok)
		}
		return ok
	}
	// quiet is set when settle saw a turn on its way and none of its events
	// has come yet. The claim that starts a turn from the waiting messages is
	// also held for a moment when it finds none, so that sign can be false:
	// recheck then ends the reply instead of waiting for a turn that never
	// comes, which would leave the sender refused as busy.
	quiet := failed
	recheck := time.NewTicker(time.Second)
	defer recheck.Stop()
	for {
		ended := false
		var again <-chan time.Time
		if quiet {
			again = recheck.C
		}
		select {
		case <-again:
			if settle() {
				return
			}
			continue
		case ev, ok := <-events:
			if !ok {
				events = nil
				p := time.NewTicker(time.Second)
				defer p.Stop()
				poll = p.C
				continue
			}
			quiet = false
			if ev.To.IsWebOnly() {
				// The turn does what the owner typed at the web UI: the app
				// gets nothing of it, no preview, answer or file.
				if l != nil {
					c.removePreview(b, token, m, l)
					l = nil
				}
				if ev.Kind != session.KindTurnEnd {
					continue
				}
				after, errText, since = ev.To, "", time.Now()
				if settle() {
					return
				}
				quiet = true
				continue
			}
			// Lines that no turn wrote, such as a card, have no destination
			// and say nothing about the turn that ended last.
			if ev.To != nil || ev.Kind == session.KindTurnStart {
				after = nil
			}
			// A turn that ends unseen needs no preview.
			if ev.Kind != session.KindTurnEnd && (ev.To != nil || ev.Kind == session.KindTurnStart) {
				follow(ev.To)
			} else if ev.Kind == session.KindTurnEnd && ev.To != nil {
				m = messageTo(first, ev.To)
			}
			if l != nil {
				l.observe(ev)
			}
			switch ev.Kind {
			case session.KindError:
				errText = ev.Text
			case session.KindTurnEnd:
				ended, turn, outcome = true, ev.Turn, ev.Outcome
			}
		case <-poll:
			if info, err := c.svc.Turn(context.Background(), b.Owner, chatID); err == nil && !info.Running && info.Last != "" {
				ended = true
				// With the events gone, the transcript says which turn to
				// answer with: what ran last may be typed work.
				if t, private := c.svc.lastForApp(chatID, since); private {
					if t == 0 {
						ended, after = false, webOnly()
						if l != nil {
							c.removePreview(b, token, m, l)
							l = nil
						}
						if settle() {
							return
						}
						break
					}
					turn, outcome = t, string(store.TurnDone)
				}
				if chat, thread, ok := c.PlaceOf(context.Background(), b.ID, chatID); ok && (chat != m.Chat || thread != m.Thread) {
					if l != nil {
						c.removePreview(b, token, m, l)
						l = nil
					}
					m = messageTo(first, &session.Destination{Chat: chat, Thread: thread})
				}
			}
		case <-flush.C:
			if l != nil {
				c.flush(b, token, m, l, pace)
			}
		case <-typing.C:
			if l != nil {
				c.typing(b, token, m, l.id)
			}
		case <-c.done:
			return
		}
		if !ended {
			continue
		}
		v := c.voice(context.Background(), b, m.SenderID, m.Chat)
		if l == nil {
			l = &liveReply{mode: connectors.ReplyOff, v: v}
		}
		answer := c.answerOf(b, chatID, turn, store.TurnStatus(outcome), errText, v)
		ids := c.finish(b, token, m, l, answer)
		c.remember(b, m, chatID, ids)
		c.sendFiles(b, token, m, chatID, turn, since, answer)
		errText, outcome = "", ""
		if settle() {
			return
		}
		// A waiting message starts the next turn; its events say where it
		// answers.
		l, since, turn, quiet = nil, time.Now(), 0, true
	}
}

// settled gives the chat up when it is idle. It reports false when another turn
// runs, when its events are queued, or when one is on its way. The check is
// under smu on purpose: a message that arrives now must see either the running
// turn or the cleared flag.
func (c *Connectors) settled(b connectors.Binding, st *senderState, chatID string, events <-chan session.Event, after *session.Destination) bool {
	c.smu.Lock()
	tctx, tcancel := context.WithTimeout(context.Background(), 5*time.Second)
	// The waiting messages are read before the turn. What starts the next turn
	// claims the chat first and takes them second, so a list that is empty
	// because they were just taken is followed by a turn that runs.
	wait, perr := c.svc.Pending(tctx, b.Owner, chatID)
	if c.betweenSettleReads != nil {
		c.betweenSettleReads()
	}
	info, err := c.svc.Turn(tctx, b.Owner, chatID)
	tcancel()
	// A waiting message starts the next turn at once, and that turn may be
	// over before this point; its events are then still queued.
	if (err == nil && info.Running) || len(events) > 0 || st.joining > 0 {
		c.smu.Unlock()
		return false
	}
	// A turn that stopped or failed starts the messages of other places, which
	// need this reply too.
	if err == nil && perr == nil && (info.Last == store.TurnStopped || info.Last == store.TurnFailed) &&
		c.svc.waitingElsewhere(context.Background(), principal(b.Owner), chatID, wait, after) {
		c.smu.Unlock()
		return false
	}
	// A turn that finished starts the next one from the waiting messages
	// after it has announced its end, so for a moment the chat is idle with a
	// message waiting. That turn needs this reply.
	if err == nil && perr == nil && info.Last.Finished() && len(wait) > 0 {
		c.smu.Unlock()
		return false
	}
	st.active = false
	c.smu.Unlock()
	c.svc.access.clear(chatID)
	return true
}

// remember keeps the chat of the messages that hold an answer, in the thread
// mode, so that a reply to one of them goes on in this chat.
func (c *Connectors) remember(b connectors.Binding, m contract.ConnectorMessage, chatID string, ids []string) {
	if b.ConversationMode() != connectors.ConversationThread {
		return
	}
	for _, id := range ids {
		if err := c.o.Store.SetChat(context.Background(), b.ID, replyKey(m.Chat, id), chatID); err != nil {
			c.log.Warn("studio: could not keep the chat of a connector answer", "binding", b.ID, "error", err)
		}
	}
}

// answerOf is what the sender reads for the turn that just ended.
func (c *Connectors) answerOf(b connectors.Binding, chatID string, turn int, outcome store.TurnStatus, errText string, v hostmsg.Voice) string {
	var info store.TurnInfo
	// The event comes before the store records the outcome, so look again for
	// up to five seconds. Close ends the wait at once.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
wait:
	for range 250 {
		// A stopped or failed turn starts the messages of other places at
		// once: what the chat says now is about theirs.
		if outcome != "" && !outcome.Finished() {
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var err error
		info, err = c.svc.Turn(ctx, b.Owner, chatID)
		cancel()
		if err != nil || !info.Running {
			break
		}
		select {
		case <-c.done:
			break wait
		case <-tick.C:
		}
	}
	if outcome != "" {
		info.Last = outcome
	}
	switch info.Last {
	case store.TurnStopped:
		return v.T("stopped")
	case store.TurnInterrupted:
		return v.T("interrupted")
	case store.TurnFailed:
		if errText == "" {
			return v.T("failed")
		}
		return errText
	}
	fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if t := strings.TrimSpace(c.svc.finalTextOf(fctx, chatID, turn)); t != "" {
		return t
	}
	return v.T("no_answer")
}

func isAgentMissing(err error) bool {
	return err != nil && strings.Contains(err.Error(), "agents: not found")
}

// Forward sends a notification of a user to the chat of each enabled binding of
// that user that has one. The title and the text go, never the link. The inbox
// calls it on the frontend that stored the notification, so a notification is
// sent once. It does not wait, and a failure is only logged.
//
// What goes: a connector that stopped, and the items of triggers that ask for
// it (ToChat): a reminder, a one-off timer set from a chat with no route, a
// line of a watch that reports to the Inbox and an approval that waits. The
// result of any other run does not go: the delivery route of
// its trigger says which connection gets it, and a trigger without one stays in
// the Inbox. The news of the system (a backend update, a finished install) and
// a notification with no source stay in the Inbox and in browser push.
func (c *Connectors) Forward(ctx context.Context, n notify.Notification) {
	if n.Source != notify.SourceConnector && (n.Source != notify.SourceTrigger || !n.ToChat) {
		return
	}
	if c.closed() {
		return
	}
	bindings, err := c.o.Store.ListBindings(ctx, n.Principal)
	if err != nil {
		c.log.Warn("studio: could not list the bindings to forward a notification", "error", err)
		return
	}
	text := strings.TrimSpace(n.Title + "\n" + n.Body)
	for _, b := range bindings {
		if !b.Enabled || b.CredentialsOnly() {
			continue
		}
		// A notice can hold private text: without a chat the owner set, only a
		// paired chat takes them, never a chat that was only allowed.
		target := c.notifyTarget(ctx, b)
		chat := target.Chat
		if chat == "" || target.Source == connectors.NotifyAllowed {
			continue
		}
		token, err := c.openToken(ctx, b)
		if err != nil {
			c.log.Warn("studio: could not read a bot token to forward a notification", "binding", b.ID)
			continue
		}
		if !c.spawn(func() { c.say(b, token, chat, "", text) }) {
			return // closed meanwhile
		}
	}
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
