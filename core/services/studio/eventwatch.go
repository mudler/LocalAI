// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The watcher host loop: it polls the add-on of each watched event that an
// enabled start uses, and hands the events to those starts.
//
// State mode: single runner. The loop runs on the frontend that leads the
// triggers; the cursors are in the trigger store, so a new leader goes on
// from them. The per-owner rate cap is memory of the leader and starts again
// when the leader changes.
const (
	// MinPollInterval is the host's floor between two polls of one source.
	MinPollInterval = time.Minute
	// MaxPolledPerHour is the most polled events one owner takes in an hour.
	// The rest are skipped: the cursor moves on.
	MaxPolledPerHour = 200

	maxPollBackoff = time.Hour
	// pollFailuresToTell is how many failed polls in a row tell the owner.
	pollFailuresToTell = 3
	pollWorkers        = 4
)

// ErrAddonsElsewhere is the answer of a Poll on a process that runs no
// add-ons: nothing is polled and nothing is told.
var ErrAddonsElsewhere = errors.New("studio: this process runs no add-ons")

type eventWatch struct {
	pass  sync.Mutex // one pass at a time
	mu    sync.Mutex // guards owner
	owner map[string]*ownerWindow
}

// ownerWindow counts the polled events of one owner in the current hour.
type ownerWindow struct {
	start          time.Time
	taken, skipped int
	// seen are the dedupe keys of the events taken.
	seen map[string]bool
}

// polledSource is one (owner, add-on, type, connection, setup) that enabled
// starts use, with those starts.
type polledSource struct {
	key, owner, addon, binding string
	setup                      map[string]string
	decl                       contract.EventDeclaration
	starts                     []triggers.Trigger
}

// sourceKey names a source. Setup is read in the order of its names.
func sourceKey(owner, addon, typ, binding string, setup map[string]string) string {
	parts := []string{owner, addon, typ, binding}
	for _, k := range slices.Sorted(maps.Keys(setup)) {
		parts = append(parts, k, setup[k])
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// startEventWatch runs the loop beside Run until the host stops.
func (h *Triggers) startEventWatch(ctx context.Context) {
	if h.o.Poll == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shut {
		return
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-h.done:
				cancel()
			case <-ctx.Done():
			}
		}()
		tick := time.NewTicker(h.o.Tick)
		defer tick.Stop()
		for ctx.Err() == nil {
			if h.leads(ctx) {
				if err := h.PollEvents(ctx); err != nil && ctx.Err() == nil {
					h.log.Warn("studio: could not poll the watched events", "error", err)
				}
			}
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
	}()
}

func (h *Triggers) leads(ctx context.Context) bool { return h.o.Lead == nil || h.o.Lead(ctx) }

// pollInterval is the shortest time between two polls of a source of d.
func (h *Triggers) pollInterval(d contract.EventDeclaration) time.Duration {
	out := MinPollInterval
	if h.o.PollInterval != nil {
		out = max(out, h.o.PollInterval())
	}
	return max(out, time.Duration(d.MinIntervalSeconds)*time.Second)
}

// polledSources groups the enabled starts of watched events by what a poll
// reads.
// It also returns what tells whether the cursor of a source that is not in
// the list can go.
func (h *Triggers) polledSources(ctx context.Context) (map[string]*polledSource, func(triggers.EventCursor) bool, error) {
	list, err := h.o.Store.EnabledTriggers(ctx)
	if err != nil {
		return nil, nil, err
	}
	srcs, err := h.o.Catalog(ctx)
	if err != nil {
		return nil, nil, err
	}
	decls := map[string]contract.EventDeclaration{}
	for _, s := range srcs {
		for _, d := range s.Events {
			if d.Detection() == contract.DetectWatch {
				decls[s.ID+"\x00"+d.Type] = d
			}
		}
	}
	out := map[string]*polledSource{}
	used := map[string]bool{}
	for _, t := range list {
		if t.Kind != triggers.KindEvent || t.Proposed || t.IsChange() {
			continue
		}
		used[t.Owner+"\x00"+t.Source+"\x00"+t.EventType] = true
		d, ok := decls[t.Source+"\x00"+t.EventType]
		if !ok {
			continue
		}
		binding, setup := splitSetup(d, t.Setup)
		if connectionSetup(d) != "" && binding == "" {
			continue
		}
		key := sourceKey(t.Owner, t.Source, d.Type, binding, setup)
		p := out[key]
		if p == nil {
			p = &polledSource{key: key, owner: t.Owner, addon: t.Source, binding: binding, setup: setup, decl: d}
			out[key] = p
		}
		p.starts = append(p.starts, t)
	}
	// A cursor goes when no enabled start takes its event, or its starts now
	// choose another setup. It stays while the add-on is in no catalog (an
	// upgrade, a server that is starting), so nothing is missed.
	gone := func(c triggers.EventCursor) bool {
		_, known := decls[c.Addon+"\x00"+c.Type]
		return !used[c.Owner+"\x00"+c.Addon+"\x00"+c.Type] || (known && out[c.Key] == nil)
	}
	return out, gone, nil
}

// PollEvents makes one pass over the watched events: it polls every source
// that is due and forgets the cursor of a source no enabled start uses, so
// that a start switched on again replays nothing. A test calls it instead of
// the loop.
func (h *Triggers) PollEvents(ctx context.Context) error {
	if h.o.Poll == nil || h.o.Catalog == nil {
		return nil
	}
	h.events.pass.Lock()
	defer h.events.pass.Unlock()
	srcs, gone, err := h.polledSources(ctx)
	if errors.Is(err, ErrAddonsElsewhere) {
		return nil // the add-ons and their watches are on another process
	} else if err != nil {
		return err
	}
	cursors, err := h.o.Store.EventCursors(ctx)
	if err != nil {
		return err
	}
	have := map[string]triggers.EventCursor{}
	for _, c := range cursors {
		if gone(c) {
			if err := h.o.Store.DeleteEventCursor(ctx, c.Key); err != nil {
				return err
			}
			continue
		}
		have[c.Key] = c
	}
	now := h.o.Clock()
	var wg sync.WaitGroup
	slots := make(chan struct{}, pollWorkers)
	for _, key := range slices.Sorted(maps.Keys(srcs)) {
		src := srcs[key]
		c, ok := have[key]
		if !ok {
			c = triggers.EventCursor{Key: key, Owner: src.owner, Addon: src.addon, Type: src.decl.Type}
		}
		// Every start was switched on after the last poll: the cursor is from
		// before they watched.
		if c.Cursor != "" && !slices.ContainsFunc(src.starts, func(t triggers.Trigger) bool { return !t.Since.After(c.Polled) }) {
			c.Cursor, c.Next = "", time.Time{}
		}
		if now.Before(c.Next) {
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			h.pollSource(ctx, src, c)
		}()
	}
	wg.Wait()
	return nil
}

// pollSource polls one source, hands over its events and saves the cursor.
// The cursor is saved after the events, so a stop in between repeats them and
// the dedupe keys drop the repeats.
func (h *Triggers) pollSource(ctx context.Context, src *polledSource, c triggers.EventCursor) {
	interval := h.pollInterval(src.decl)
	resp, err := h.poll(ctx, src, c.Cursor)
	if ctx.Err() != nil || errors.Is(err, ErrAddonsElsewhere) {
		return
	}
	now := h.o.Clock()
	var skip *triggers.SkipError
	if errors.As(err, &skip) {
		c.Next = now.Add(interval) // the owner cannot run: asked again later
		h.saveCursor(ctx, c)
		return
	}
	if err == nil && h.leads(ctx) {
		err = h.handOver(ctx, src, resp.Events)
	} else if err == nil {
		return
	}
	var limited *contract.ErrRateLimited
	switch {
	case errors.As(err, &limited):
		c.Next = now.Add(max(interval, time.Duration(limited.Seconds())*time.Second))
	case err != nil:
		if c.Failures == 0 {
			c.FailingSince = now
		}
		c.Failures++
		wait := interval
		for i := 1; i < c.Failures && wait < maxPollBackoff; i++ {
			wait *= 2
		}
		c.Next = now.Add(min(wait, maxPollBackoff))
		h.log.Warn("studio: a poll of a watched event failed", "addon", src.addon, "type", src.decl.Type, "failures", c.Failures, "error", err)
		if c.Failures >= pollFailuresToTell || needsPerson(err) {
			h.tellSource(ctx, src, "fail:"+src.key, strconv.FormatInt(c.FailingSince.Unix(), 10), notify.StatusFailed,
				"This automation cannot check for new events", pollReason(err))
		}
	default:
		if resp.Reset {
			h.tellSource(ctx, src, "reset:"+src.key, strconv.FormatInt(now.Unix(), 10), notify.StatusFailed,
				"Some events may have been missed", "The source lost its place, so this automation goes on from now.")
		}
		c.Cursor, c.Polled, c.Failures, c.FailingSince = resp.Cursor, now, 0, time.Time{}
		c.Next = now.Add(max(interval, time.Duration(resp.RetryAfter)*time.Second))
	}
	h.saveCursor(ctx, c)
}

func (h *Triggers) saveCursor(ctx context.Context, c triggers.EventCursor) {
	if err := h.o.Store.PutEventCursor(context.WithoutCancel(ctx), c); err != nil {
		h.log.Warn("studio: could not save the cursor of a watched event", "addon", c.Addon, "type", c.Type, "error", err)
	}
}

var errNoReportGrant = errors.New("studio: the add-on may not report changes")

// poll asks the add-on once, as the owner of the source may. A SkipError says
// that the owner cannot run anything now.
func (h *Triggers) poll(ctx context.Context, src *polledSource, cursor string) (contract.EventsResponse, error) {
	var none contract.EventsResponse
	// The owner is checked before the connection is opened: a disabled
	// account reads nothing.
	var skip *triggers.SkipError
	if err := h.checkOwner(ctx, src.starts[0]); errors.As(err, &skip) {
		return none, skip
	} else if err != nil {
		return none, err
	}
	if h.o.AddonAccess != nil {
		allowed, err := h.o.AddonAccess(ctx, src.owner)
		if err != nil {
			return none, err
		}
		if !allowed[src.addon] {
			return none, &triggers.SkipError{Reason: "the owner may not use the add-on"}
		}
	}
	switch err := h.addonAccess(ctx, src.owner, src.addon); {
	case errors.Is(err, connectors.ErrForbidden):
		return none, &triggers.SkipError{Reason: "the owner may not use the add-on"}
	case err != nil:
		return none, err // unavailable: nothing is asked, and the poll is tried again
	}
	// A resource chosen at the start can stop being the owner's (a share
	// ends): it is checked at each poll, so that its events stop with it.
	if err := h.checkResources(ctx, src.owner, src.addon, src.decl, src.setup); err != nil {
		return none, &triggers.SkipError{Reason: "the owner may no longer use the resource of the start"}
	}
	if h.o.MayReport != nil && !h.o.MayReport(src.addon) {
		return none, errNoReportGrant
	}
	req := contract.EventsRequest{Op: contract.EventsPollOp, Type: src.decl.Type, Binding: src.binding, Setup: src.setup, Cursor: cursor}
	if err := req.Validate(src.decl); err != nil {
		return none, err
	}
	if err := h.eventCredential(ctx, src.owner, src.addon, &req); err != nil {
		return none, errors.Join(errConnection, err)
	}
	ctx, cancel := context.WithTimeout(ctx, contract.EventsTimeout)
	defer cancel()
	resp, err := h.o.Poll(ctx, src.addon, req)
	if err != nil {
		return none, err
	}
	if err := resp.Validate(req, src.decl); err != nil {
		return none, err
	}
	return resp, nil
}

var errConnection = errors.New("studio: the connection cannot be used")

// needsPerson reports a failure that no retry mends.
func needsPerson(err error) bool {
	return errors.Is(err, errNoReportGrant) || errors.Is(err, ErrReconnectNeeded) || errors.Is(err, ErrOwnerReconnectNeeded)
}

// pollReason words a failure for the owner. It repeats no text of the add-on
// or of the service.
func pollReason(err error) string {
	switch {
	case errors.Is(err, errNoReportGrant):
		return "The add-on is not allowed to report changes. Allow it on the add-on's page."
	case errors.Is(err, ErrReconnectNeeded), errors.Is(err, ErrOwnerReconnectNeeded):
		return "The connection must be connected again."
	case errors.Is(err, errConnection):
		return "The connection of this automation cannot be used. Check it, or choose another."
	}
	return "The add-on did not answer. LocalAI keeps trying."
}

// handOver gives the events of a poll to the starts of the source, up to the
// owner's rate cap.
func (h *Triggers) handOver(ctx context.Context, src *polledSource, evs []contract.PolledEvent) error {
	if len(evs) == 0 {
		return nil
	}
	only := make([]string, len(src.starts))
	for i, t := range src.starts {
		only[i] = t.ID
	}
	// The source is part of the key: two folders may number their items
	// alike.
	keys := make([]string, len(evs))
	for i, ev := range evs {
		keys[i] = src.key[:12] + ":" + ev.DedupeKey
	}
	taken, skipped, window := h.admit(src.owner, keys)
	for i, ev := range evs {
		if !taken[i] {
			continue
		}
		err := h.Emit(ctx, EmitInput{Owner: src.owner, Addon: src.addon, Decl: src.decl, Payload: ev.Payload,
			DedupeKey: keys[i], Only: only, Outside: true})
		if err != nil {
			return err
		}
	}
	if skipped > 0 {
		h.tellSource(ctx, src, "flood", strconv.FormatInt(window.Unix(), 10), notify.StatusFailed, "Too many events: some were skipped",
			strconv.Itoa(skipped)+" events were skipped this hour. At most "+strconv.Itoa(MaxPolledPerHour)+" start automations in one hour.")
	}
	return nil
}

// admit counts the events of keys against the owner's hour. It tells which of
// them to take, how many were skipped in this window so far, and when it
// began. A poll that fails is made again with the same events, so a key counts
// once in a window.
func (h *Triggers) admit(owner string, keys []string) (taken []bool, skipped int, window time.Time) {
	now := h.o.Clock()
	h.events.mu.Lock()
	defer h.events.mu.Unlock()
	if h.events.owner == nil {
		h.events.owner = map[string]*ownerWindow{}
	}
	w := h.events.owner[owner]
	if w == nil || now.Sub(w.start) >= time.Hour {
		w = &ownerWindow{start: now, seen: map[string]bool{}}
		h.events.owner[owner] = w
	}
	taken = make([]bool, len(keys))
	fresh := 0
	for i, k := range keys {
		if w.seen[k] {
			taken[i] = true
			continue
		}
		if w.taken >= MaxPolledPerHour {
			fresh++
			continue
		}
		w.taken++
		w.seen[k], taken[i] = true, true
	}
	w.skipped += fresh
	if fresh == 0 {
		return taken, 0, w.start
	}
	return taken, w.skipped, w.start
}

// tellSource keeps one Inbox row for key, announced again when id changes.
func (h *Triggers) tellSource(ctx context.Context, src *polledSource, key, id, status, title, body string) {
	if h.svc.d.Notify == nil {
		return
	}
	t := src.starts[0]
	_, _, err := h.svc.d.Notify.Upsert(context.WithoutCancel(ctx), notify.Notification{Principal: src.owner, Kind: notify.KindNeedsAttention, Status: status,
		Source: notify.SourceTrigger, Key: "events:" + key, Ids: []string{id}, Title: t.Name + ": " + title, Body: body,
		Link: "/app/triggers/" + url.PathEscape(t.ID)}, notify.ModeSet)
	if err != nil {
		h.log.Warn("studio: could not add a notification", "error", err)
	}
}
