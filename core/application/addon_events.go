package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// RegisterAddonEvents registers events.emit over the trigger host of the
// chats. It registers nothing without a host operation channel. The trigger
// host is looked up at each call: it is built after the broker, and a server
// with triggers off drops the events.
func (a *Application) RegisterAddonEvents() error {
	if a.addonHostOps == nil {
		return nil
	}
	return hostops.RegisterEvents(a.addonHostOps.Broker, a.addonEventHost())
}

// addonEventHost is the events.emit of this server.
func (a *Application) addonEventHost() addonEvents {
	return addonEvents{
		addons: func() eventAddons {
			if a.addonManager == nil {
				return nil
			}
			return a.addonManager
		},
		triggers: func() eventTriggers {
			if h := a.StudioTriggers(); h != nil {
				return h
			}
			return nil
		},
		reminders: a.addonReminderIngest,
		mayUse:    a.addonAllowed,
		chats:     a.addonChats,
		access:    a.studioAddonAccess(),
		limiter:   &a.addonDeliveries,
		base:      a.applicationConfig.Context,
		runs:      &a.addonDeliveryRuns,
	}
}

// addonChats says whether a person may use the chats, and so have automations
// and deliveries of their events.
func (a *Application) addonChats(userID string) bool {
	return addonFeatureCheck(a.authDB)(userID, auth.FeatureChats)
}

// eventAddons and eventTriggers are what events.emit needs of the add-on
// manager and of the trigger host.
type (
	eventAddons interface {
		DeclaredEvent(ctx context.Context, addonID, typ string) (contract.EventDeclaration, bool, error)
		Subscribers(ctx context.Context, source, typ string) ([]string, error)
		HasReminderSources(ctx context.Context, addonID string) (bool, error)
		Deliver(ctx context.Context, addonID string, ev contract.DeliveredEvent) error
	}
	eventTriggers interface {
		Emit(ctx context.Context, in studio.EmitInput) error
		ChainOfChat(ctx context.Context, owner, chatID string) contract.EventChain
	}
)

// addonEvents answers events.emit: the type must be one the add-on's current
// package declares, the thing of a reminder source is recorded, and the event
// goes to the owner's watches. addons and triggers answer nil while the server
// has none.
type addonEvents struct {
	addons   func() eventAddons
	triggers func() eventTriggers
	// mayUse says whether user may use an add-on. An event goes only to the
	// subscribers that its owner may use: a delivery runs as the owner.
	mayUse func(ctx context.Context, user, addonID string) bool
	// chats says whether the owner of an event may use the chats. Without
	// them the event only reaches the reminder records. Nil: nobody, so that a
	// host built without the check starts nothing.
	chats func(userID string) bool
	// reminders takes the reports of reminder sources; nil, or answering nil,
	// while the server keeps no reminders.
	reminders func() *reminders.Ingest
	// access is the per-user add-on access of the owner of an event
	// (Application.studioAddonAccess): connectors.ErrForbidden for an add-on
	// the owner may not use, another error when it cannot answer. Neither
	// the add-on policy nor the gateway sees an event or a delivery, so the
	// source and each subscriber ask here. Nil: every add-on.
	access  func(ctx context.Context, user, addonID string) error
	limiter *deliveryLimiter
	// base is the context of the application, and runs its deliveries.
	base context.Context
	runs *deliveryRuns
}

// deliveryRuns are the goroutines that deliver events. They end with the
// application: Shutdown stops them and waits for them.
type deliveryRuns struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	stopped bool
	done    chan struct{} // closed by stop; made on first use
}

// start runs f in a goroutine with a context that carries the values of
// values and ends when base ends or at stop. Nothing starts after stop.
func (r *deliveryRuns) start(base, values context.Context, f func(context.Context)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	if r.done == nil {
		r.done = make(chan struct{})
	}
	done := r.done
	// The values are those of the emit; its end, which is the end of the
	// add-on's callback, does not stop the delivery.
	ctx, cancel := context.WithCancel(context.WithoutCancel(values))
	unhook := context.AfterFunc(base, cancel)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel()
		defer unhook()
		go func() {
			select {
			case <-done:
				cancel()
			case <-ctx.Done():
			}
		}()
		f(ctx)
	}()
}

func (r *deliveryRuns) stop() {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		if r.done != nil {
			close(r.done)
		}
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (d addonEvents) Emit(ctx context.Context, c hostops.EmitCall) (string, error) {
	// The context is the one of the add-on's callback. The level of the call
	// that made the change comes from the host's record of it.
	ctx = privacy.WithLevel(ctx, c.Privacy)
	m := d.addons()
	if m == nil {
		return "", fmt.Errorf("%w: add-ons are off", hostops.ErrForbidden)
	}
	// The event of an add-on its owner may not use goes nowhere, and the
	// add-on is not told (as studio.Triggers.Emit). A check that cannot
	// answer takes nothing: the add-on reports the change again.
	if d.access != nil {
		switch err := d.access(ctx, c.OwnerID, c.AddonID); {
		case errors.Is(err, connectors.ErrForbidden):
			return "", nil
		case err != nil:
			return "", err
		}
	}
	decl, ok, err := m.DeclaredEvent(ctx, c.AddonID, c.Type)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: the add-on does not declare the event type %s", hostops.ErrBadRequest, c.Type)
	}
	// The payload must match the declared fields, so that a start, a
	// condition or a picker can rely on their types. The refusal names the
	// path, never the value.
	if err := contract.ValidateEventPayload(decl, c.Payload); err != nil {
		xlog.Warn("add-on event refused", "addon", c.AddonID, "type", c.Type, "error", err)
		return "", fmt.Errorf("%w: %s", hostops.ErrBadRequest, err.Error())
	}
	outcome, err := d.remind(ctx, m, decl, c)
	if err != nil {
		return "", err
	}
	// The broker asks no feature of the local owner.
	if c.State || (c.Mode != "local-owner" && (d.chats == nil || !d.chats(c.OwnerID))) {
		return outcome, nil
	}
	// A chat turn's tool calls carry no chain: the one of a trigger run's
	// chat is found from the run, so that a loop of triggers ends.
	if h := d.triggers(); h != nil && !c.Chain.Caused() {
		c.Chain = h.ChainOfChat(ctx, c.OwnerID, c.ChatID)
	}
	// The subscribers come last: after an error the add-on reports the
	// change again, and they must not get it twice.
	if err := d.emitToTriggers(ctx, decl, c); err != nil {
		return "", err
	}
	d.deliver(ctx, m, c)
	return outcome, nil
}

// remind hands the event to the reminder records, which need neither triggers
// nor chats.
func (d addonEvents) remind(ctx context.Context, m eventAddons, decl contract.EventDeclaration, c hostops.EmitCall) (string, error) {
	source := decl.Recipients != ""
	if !source && (c.State || decl.Lifecycle == contract.EventDeleted) {
		has, err := m.HasReminderSources(ctx, c.AddonID)
		if err != nil {
			return "", err
		}
		if c.State && !has {
			return "", fmt.Errorf("%w: state needs an add-on with a reminder source", hostops.ErrBadRequest)
		}
		source = has && decl.Lifecycle == contract.EventDeleted
	}
	if !source {
		return "", nil
	}
	var in *reminders.Ingest
	if d.reminders != nil {
		in = d.reminders()
	}
	if in == nil {
		return contract.RemindersSkipped, nil
	}
	outcome, err := in.Apply(ctx, reminders.Report{Addon: c.AddonID, Resource: c.ResourceID, Decl: decl, Payload: c.Payload})
	if errors.Is(err, reminders.ErrBadReport) {
		return "", fmt.Errorf("%w: %s", hostops.ErrBadRequest, err.Error())
	}
	return outcome, err
}

func (d addonEvents) emitToTriggers(ctx context.Context, decl contract.EventDeclaration, c hostops.EmitCall) error {
	h := d.triggers()
	if h == nil {
		return nil // no triggers on this server: nobody watches
	}
	err := h.Emit(ctx, studio.EmitInput{Owner: c.OwnerID, Addon: c.AddonID, Decl: decl, ChatID: c.ChatID, CredentialID: c.CredentialID,
		Payload: c.Payload, DedupeKey: c.DedupeKey, Chain: c.Chain})
	if errors.Is(err, studio.ErrEventNotDeclared) {
		return fmt.Errorf("%w: %s", hostops.ErrBadRequest, err.Error())
	}
	return err
}

// deliveryBackoff is the wait before each new attempt of a delivery that
// failed. The deliveries of one event run in the background, on the frontend
// that took the event, and a restart drops the attempts still to come: the
// add-on still drops a repeat by the event ID.
var deliveryBackoff = []time.Duration{time.Second, 10 * time.Second, time.Minute}

// deliver hands an event that an add-on reported to the add-ons
// that subscribe to its type (contract.EventsDeliverOp). The event of a
// request that may keep no content (incognito, zero retention) is not
// delivered: the add-on that reacts could keep it.
func (d addonEvents) deliver(ctx context.Context, m eventAddons, c hostops.EmitCall) {
	if !privacy.Allows(ctx, privacy.StoreContent) {
		return
	}
	subs, err := m.Subscribers(ctx, c.AddonID, c.Type)
	if err != nil {
		xlog.Warn("add-on event not delivered: could not list the subscribers", "addon", c.AddonID, "type", c.Type, "error", err)
		return
	}
	if len(subs) == 0 {
		return
	}
	ev := deliveredEvent(c, time.Now())
	if ev.Hops >= contract.MaxDeliveryHops {
		// The add-ons reacted to one another too many times in a row.
		xlog.Warn("add-on event not delivered: too many add-ons reacted to one another", "addon", c.AddonID, "type", c.Type,
			"trace", ev.Trace, "hops", ev.Hops)
		return
	}
	// The delivery runs as the actor of the emit, so that what the
	// subscriber reports in it is the owner's, one hop further.
	dctx := hostops.WithDeliveryActor(ctx, contract.Actor{UserID: c.OwnerID, CredentialID: c.CredentialID, Mode: c.Mode})
	for _, id := range subs {
		if d.mayUse != nil && !d.mayUse(ctx, c.OwnerID, id) {
			continue
		}
		if !d.limiter.allow(c.OwnerID, id, time.Now()) {
			xlog.Warn("add-on event not delivered: the subscriber got too many events in the last minute", "addon", id, "type", c.Type,
				"trace", ev.Trace)
			continue
		}
		d.runs.start(d.base, dctx, func(ctx context.Context) { deliverWithRetry(ctx, m, id, ev, d.subscriberAccess(c.OwnerID, id)) })
	}
}

// deliveredEvent is the event of an emit, as a subscriber gets it. Its ID is
// stable for one change when the add-on gave a dedupe key.
func deliveredEvent(c hostops.EmitCall, now time.Time) contract.DeliveredEvent {
	key := c.DedupeKey
	if key == "" {
		key = now.UTC().Format(time.RFC3339Nano)
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s", c.OwnerID, c.AddonID, c.Type, key))
	id := "ev-" + hex.EncodeToString(sum[:16])
	ev := contract.DeliveredEvent{ID: id, Type: c.Type, Source: c.AddonID, Owner: c.OwnerID, Occurred: now.UTC(),
		Payload: c.Payload, ReplyTo: c.ChatID, Trace: id}
	// An event emitted in a call that an event caused (a delivery, or a step
	// of an automation that an event started) continues that chain.
	if c.Chain.Caused() && c.Chain.Valid() {
		ev.Trace, ev.Hops = c.Chain.Trace, c.Chain.Hops
	}
	return ev
}

// subscriberAccess asks, before each attempt of a delivery, whether the owner
// of the event may still use the subscriber: access can be taken away while
// the attempts wait. Nil: every add-on.
func (d addonEvents) subscriberAccess(owner, addonID string) func(context.Context) error {
	if d.access == nil {
		return nil
	}
	return func(ctx context.Context) error { return d.access(ctx, owner, addonID) }
}

// errAccessUnchecked is the failed attempt of a delivery whose access check
// could not answer: nothing was sent, and the attempt is made again.
var errAccessUnchecked = errors.New("the access to the add-on could not be checked")

func deliverWithRetry(ctx context.Context, m eventAddons, addonID string, ev contract.DeliveredEvent, access func(context.Context) error) {
	for attempt := 0; ; attempt++ {
		var err error
		if access != nil {
			err = access(ctx)
			if errors.Is(err, connectors.ErrForbidden) {
				return // the owner may not use the subscriber now
			}
			if err != nil {
				xlog.Warn("add-on event not delivered yet: the access check did not answer", "addon", addonID, "event", ev.ID, "error", err)
				err = errAccessUnchecked
			}
		}
		if err == nil {
			dctx, cancel := context.WithTimeout(ctx, contract.DeliverTimeout)
			err = m.Deliver(dctx, addonID, ev)
			cancel()
		}
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			return // the application stops
		}
		if undeliverable(err) || attempt >= len(deliveryBackoff) {
			xlog.Warn("add-on event not delivered", "addon", addonID, "type", ev.Type, "event", ev.ID, "error", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(deliveryBackoff[attempt]):
		}
	}
}

// undeliverable reports a failure that another attempt would only repeat: the
// add-on cannot take the event, or it refused it. A request that was not sent
// for another reason (a busy or restarting add-on) is tried again.
func undeliverable(err error) bool {
	return errors.Is(err, addonruntime.ErrUndeliverable) || errors.Is(err, addonruntime.ErrDenied) || errors.Is(err, contract.ErrRefused)
}

// deliveryRate bounds the deliveries of one owner's events to one subscriber
// in a minute. The hop cap ends a chain only while each event is emitted
// inside the call that the previous one caused; an add-on can also act on a
// delivered event later, in a call that nothing caused (a person's own call,
// or a change its watch reports), and so start a new chain. This bound holds
// whatever the add-ons do. It is kept per frontend: in a cluster each
// frontend that takes events counts its own.
const (
	deliveryRateWindow = time.Minute
	deliveryRateMax    = 60
	// deliveryRateKeys bounds the table; past it the oldest windows go.
	deliveryRateKeys = 4096
)

type deliveryLimiter struct {
	mu   sync.Mutex
	seen map[string]*deliveryWindow
}

type deliveryWindow struct {
	start time.Time
	n     int
}

// allow counts one delivery of an event of owner to the add-on addon at now,
// and reports whether it stays within deliveryRateMax in its window.
func (l *deliveryLimiter) allow(owner, addon string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]*deliveryWindow{}
	}
	k := owner + "\x00" + addon
	w := l.seen[k]
	if w == nil || now.Sub(w.start) >= deliveryRateWindow {
		if w == nil && len(l.seen) >= deliveryRateKeys {
			for key, old := range l.seen {
				if now.Sub(old.start) >= deliveryRateWindow {
					delete(l.seen, key)
				}
			}
			if len(l.seen) >= deliveryRateKeys {
				return false
			}
		}
		w = &deliveryWindow{start: now}
		l.seen[k] = w
	}
	if w.n >= deliveryRateMax {
		return false
	}
	w.n++
	return true
}
