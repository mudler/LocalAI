package reclaim

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// RecentEvents is how many reclaim events the enforcer keeps in memory.
const RecentEvents = 100

// ErrNoCollector is returned for a category that has no registered collector.
var ErrNoCollector = errors.New("no collector is registered for this storage category")

// SettingsSource gives the enforcer the settings on every call, so that a
// change made while the server runs applies at the next check. The config
// package implements it over the application configuration; it cannot be
// imported here because it imports this package.
type SettingsSource interface {
	// Interval is the time between two background checks. A value of 0 or
	// less means DefaultInterval.
	Interval() time.Duration
	// Settings returns the settings of one category, as the user wrote them.
	Settings(Category) Settings
}

// StorageLimitError reports that a category cannot get under its limit,
// because protected items, or a write larger than the limit, leave too little
// to delete. The enforcer deletes nothing when it returns this error.
type StorageLimitError struct {
	Category Category
	// Needed is the size of the write that triggered the check, in bytes.
	// It is 0 for a check made by the timer.
	Needed int64
	// LimitKind names the limit that cannot be met: "max_size", "min_free",
	// or "disk_total" when the write is larger than the whole disk.
	LimitKind string
	// Limit is that limit in bytes: the cap, or the free space to keep.
	Limit int64
	// Shortfall is how many bytes would still be missing after every item
	// that may be deleted is gone.
	Shortfall int64
	// Freeable is how many bytes the unprotected items hold.
	Freeable int64
	// Kept is how many bytes of the category stay when everything that may be
	// deleted is gone: protected items and the files that stay with them.
	Kept int64
	// TooLarge is true when the write alone is above the limit, so that
	// deleting nothing or everything gives the same answer.
	TooLarge bool
}

func (e *StorageLimitError) Error() string {
	return fmt.Sprintf("storage limit of %s not met: %s %d bytes, %d bytes needed, %d bytes missing after deleting everything that is not protected (%d bytes)",
		e.Category, e.LimitKind, e.Limit, e.Needed, e.Shortfall, e.Freeable)
}

// Report is a plan for one category together with the facts it was made from.
type Report struct {
	Category Category
	// Enabled is whether the category is switched on. A disabled category is
	// never deleted from; Plan still reports what would go.
	Enabled bool
	Limits  Limits
	// Incoming is the size of the write the plan makes room for.
	Incoming int64
	// Used is the bytes that the items of the category use.
	Used      int64
	ItemCount int
	// DiskFree and DiskTotal are 0 when the disk could not be read.
	DiskFree  int64
	DiskTotal int64
	// Plan lists the evictions in order.
	Plan Plan
	// Items lists every item of the category, protected ones included.
	Items []Item
	// Protected lists the items that were skipped because they are in use.
	Protected []Item
	// Limit is the limit that is not met when the plan is not sufficient.
	LimitKind string
	Limit     int64
	// Kept and TooLarge say why the plan is not sufficient, as in
	// StorageLimitError.
	Kept     int64
	TooLarge bool
}

// Result is what Reclaim did.
type Result struct {
	Report
	// Deleted lists the evictions that were carried out, in order.
	Deleted []Eviction
	// BytesFreed is the sum of the sizes of Deleted.
	BytesFreed int64
	// Skipped lists the evictions that the collector left alone, because the
	// item came into use after the plan was made.
	Skipped []Eviction
	// Failed lists the evictions whose delete returned an error.
	Failed []error
}

// Enforcer deletes the least recently used items of a category when it passes
// a limit. It keeps no state that survives a restart: every check reads the
// items and the disk again.
type Enforcer struct {
	src  SettingsSource
	stat func(path string) (free, total int64, err error)
	now  func() time.Time
	warn func(msg string, args ...any)
	// pollEvery is how often the loop looks for a changed interval.
	pollEvery time.Duration

	warnedNoTotal sync.Map // Category -> struct{}: the warning was given

	mu         sync.Mutex
	collectors map[Category]Collector
	locks      map[Category]chan struct{}

	evMu   sync.Mutex
	events []Event

	loopMu sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// Option changes an Enforcer. They exist for tests.
type Option func(*Enforcer)

// WithDiskStat replaces the call that reads free and total disk space.
func WithDiskStat(f func(path string) (free, total int64, err error)) Option {
	return func(e *Enforcer) { e.stat = f }
}

// WithClock replaces the clock.
func WithClock(now func() time.Time) Option {
	return func(e *Enforcer) { e.now = now }
}

// WithIntervalPoll replaces how often the background loop checks whether the
// interval of the settings changed. The default is one second.
func WithIntervalPoll(d time.Duration) Option {
	return func(e *Enforcer) { e.pollEvery = d }
}

// WithWarn replaces the logger of warnings that the enforcer gives once.
func WithWarn(f func(msg string, args ...any)) Option {
	return func(e *Enforcer) { e.warn = f }
}

// NewEnforcer creates an enforcer that reads its settings from src.
func NewEnforcer(src SettingsSource, opts ...Option) *Enforcer {
	e := &Enforcer{
		src:        src,
		stat:       statDisk,
		now:        time.Now,
		warn:       xlog.Warn,
		pollEvery:  time.Second,
		collectors: map[Category]Collector{},
		locks:      map[Category]chan struct{}{},
	}
	for _, o := range opts {
		o(e)
	}
	return e
}

// Register adds the collector of a category. A second collector for the same
// category replaces the first.
func (e *Enforcer) Register(c Collector) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cat := c.Category()
	e.collectors[cat] = c
	if _, ok := e.locks[cat]; !ok {
		e.locks[cat] = make(chan struct{}, 1)
	}
}

// Registered lists the categories that have a collector, in the order of
// Categories.
func (e *Enforcer) Registered() []Category {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Category
	for _, c := range Categories {
		if _, ok := e.collectors[c]; ok {
			out = append(out, c)
		}
	}
	return out
}

func (e *Enforcer) collector(cat Category) (Collector, chan struct{}, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.collectors[cat]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", ErrNoCollector, cat)
	}
	return c, e.locks[cat], nil
}

// Plan computes what Reclaim would delete for a write of incoming bytes. It
// reads the settings, the items and the disk now, and deletes nothing.
func (e *Enforcer) Plan(ctx context.Context, cat Category, incoming int64) (Report, error) {
	c, _, err := e.collector(cat)
	if err != nil {
		return Report{}, err
	}
	return e.plan(ctx, c, incoming, nil)
}

// plan makes the plan of a category. A non-nil change is applied to the limits
// of the settings.
func (e *Enforcer) plan(ctx context.Context, c Collector, incoming int64, change func(Limits) Limits) (Report, error) {
	cat := c.Category()
	items, err := c.Items(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("list %s items: %w", cat, err)
	}
	// Read after the listing, so that a collector which marks its items with
	// the settings in force when it started to list can tell in Delete that a
	// plan was made with limits that have changed since.
	st := e.src.Settings(cat)
	policy, limits, err := st.Resolve(cat)
	if err != nil {
		return Report{}, err
	}
	if change != nil {
		limits = change(limits)
	}
	rep := Report{Category: cat, Enabled: st.Enabled, Limits: limits, Incoming: incoming, ItemCount: len(items), Items: items}
	counted := map[string]struct{}{}
	for _, it := range items {
		rep.Used += it.Size
		// A shared part is used space once, however many items hold it.
		for _, sp := range it.Shared {
			if _, dup := counted[sp.Key]; !dup {
				counted[sp.Key] = struct{}{}
				rep.Used += sp.Size
			}
		}
		if it.Protected {
			rep.Protected = append(rep.Protected, it)
		}
	}
	// The floor needs the disk. Read it always: the API shows it.
	if free, total, err := e.stat(c.DiskPath()); err == nil {
		rep.DiskFree, rep.DiskTotal = free, total
	} else if limits.MinFree.IsSet() {
		return Report{}, fmt.Errorf("read disk space of %s: %w", c.DiskPath(), err)
	}
	// A percentage of a disk of unknown size is 0 bytes, so the floor would
	// do nothing and say nothing. Say it, once.
	if limits.MinFree.Bytes == 0 && limits.MinFree.Percent > 0 && rep.DiskTotal == 0 {
		if _, done := e.warnedNoTotal.LoadOrStore(cat, struct{}{}); !done {
			e.warn("The file system reports a total size of 0, so the min_free percentage cannot be applied. Use an amount for min_free",
				"category", cat, "path", c.DiskPath(), "min_free_percent", limits.MinFree.Percent)
		}
	}
	// A write that is larger than the cap, or than the whole disk, can never
	// fit, however much is deleted. Say so without planning, so that nothing
	// is deleted for it.
	if kind, limit := neverFits(incoming, limits, rep.DiskTotal); kind != "" {
		rep.Plan = Plan{Sufficient: false, Shortfall: subSat(incoming, limit)}
		rep.LimitKind, rep.Limit = kind, limit
		rep.TooLarge = true
		return rep, nil
	}
	rep.Plan, err = BuildPlan(Input{
		Items: items, Policy: policy, Limits: limits, Used: rep.Used,
		DiskFree: rep.DiskFree, DiskTotal: rep.DiskTotal, Incoming: incoming, Now: e.now(),
	})
	if err != nil {
		return Report{}, err
	}
	if !rep.Plan.Sufficient {
		rep.LimitKind, rep.Limit = unmetLimit(rep)
		rep.Kept = subSat(rep.Used, rep.Plan.BytesFreed)
	}
	return rep, nil
}

// neverFits tells which limit a write of incoming bytes exceeds on its own: the
// cap of the category, or the size of the disk. It returns "" when the write
// may fit.
func neverFits(incoming int64, l Limits, diskTotal int64) (string, int64) {
	switch {
	case incoming <= 0:
		return "", 0
	case l.MaxSize > 0 && incoming > l.MaxSize:
		return "max_size", l.MaxSize
	case diskTotal > 0 && incoming > diskTotal:
		return "disk_total", diskTotal
	}
	return "", 0
}

// unmetLimit tells which limit a plan that is not sufficient fails on.
func unmetLimit(r Report) (string, int64) {
	l := r.Limits
	if l.MaxSize > 0 && r.Used+r.Incoming-r.Plan.BytesFreed > l.MaxSize {
		return "max_size", l.MaxSize
	}
	return "min_free", l.MinFree.Required(r.DiskTotal)
}

func (e *Enforcer) limitError(r Report) *StorageLimitError {
	return &StorageLimitError{
		Category: r.Category, Needed: r.Incoming, LimitKind: r.LimitKind, Limit: r.Limit,
		Shortfall: r.Plan.Shortfall, Freeable: r.Plan.BytesFreed,
		Kept: r.Kept, TooLarge: r.TooLarge,
	}
}

// acquire takes the single-flight slot of a category, or gives up when ctx is
// done.
func acquire(ctx context.Context, lock chan struct{}) error {
	select {
	case lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reclaim makes room in a category for a write of incoming bytes and applies
// the time to live. It deletes only when the category is enabled and the plan
// is sufficient. A plan that is not sufficient deletes nothing and returns a
// *StorageLimitError. Calls for the same category run one after the other.
func (e *Enforcer) Reclaim(ctx context.Context, cat Category, incoming int64) (Result, error) {
	c, lock, err := e.collector(cat)
	if err != nil {
		return Result{}, err
	}
	if err := acquire(ctx, lock); err != nil {
		return Result{}, err
	}
	defer func() { <-lock }()
	return e.reclaimLocked(ctx, c, incoming, false, nil)
}

// MakeRoom is Reclaim with limits that the caller changes, for a write that
// must happen even when a default limit cannot be kept. change gets the limits
// of the settings as the plan reads them. The category still has to be
// enabled.
func (e *Enforcer) MakeRoom(ctx context.Context, cat Category, incoming int64, change func(Limits) Limits) (Result, error) {
	c, lock, err := e.collector(cat)
	if err != nil {
		return Result{}, err
	}
	if err := acquire(ctx, lock); err != nil {
		return Result{}, err
	}
	defer func() { <-lock }()
	return e.reclaimLocked(ctx, c, incoming, false, change)
}

// Enabled reports whether a category is switched on now.
func (e *Enforcer) Enabled(cat Category) bool {
	return e.src.Settings(cat).Enabled
}

// timerEvictions is what the background check deletes of a plan: all of it
// when it meets the limits, otherwise only the items past their time to live,
// because those do not depend on the limits.
func timerEvictions(p Plan) []Eviction {
	if p.Sufficient {
		return p.Evict
	}
	var out []Eviction
	for _, ev := range p.Evict {
		if ev.Reason == ReasonTTL {
			out = append(out, ev)
		}
	}
	return out
}

// reclaimLocked plans and carries out a reclaim. With timer set, the call is
// the background check: the items past their time to live go even when the
// plan as a whole cannot meet a limit, because they do not depend on the
// caps. A write or a manual run is all or nothing: a plan that cannot meet
// its limits deletes nothing.
func (e *Enforcer) reclaimLocked(ctx context.Context, c Collector, incoming int64, timer bool, change func(Limits) Limits) (Result, error) {
	// A switched-off category costs nothing: no listing, no disk read. A
	// store that cannot be read must not fail a write that no limit covers.
	if !e.Enabled(c.Category()) {
		return Result{Report: Report{Category: c.Category(), Incoming: incoming}}, nil
	}
	rep, err := e.plan(ctx, c, incoming, change)
	if err != nil {
		return Result{}, err
	}
	res := Result{Report: rep}
	if !rep.Enabled { // switched off while the plan was made
		return res, nil
	}
	evict := rep.Plan.Evict
	var limitErr error
	if !rep.Plan.Sufficient {
		limitErr = e.limitError(rep)
		if !timer {
			xlog.Warn("Storage limit cannot be met, nothing deleted", "category", rep.Category,
				"limit", rep.LimitKind, "missing_bytes", rep.Plan.Shortfall, "incoming_bytes", incoming)
			return res, limitErr
		}
		evict = timerEvictions(rep.Plan)
		xlog.Warn("Storage limit cannot be met, only items past their time to live are deleted", "category", rep.Category,
			"limit", rep.LimitKind, "missing_bytes", rep.Plan.Shortfall, "ttl_items", len(evict))
	}
	for _, ev := range evict {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if err := c.Delete(ctx, ev.Item); err != nil {
			if errors.Is(err, ErrSkipped) {
				xlog.Info("Storage reclaim skipped an item that is in use now", "category", rep.Category, "item", ev.Item.ID, "reason", err.Error())
				res.Skipped = append(res.Skipped, ev)
				continue
			}
			xlog.Error("Storage reclaim could not delete an item", "category", rep.Category, "item", ev.Item.ID, "error", err)
			res.Failed = append(res.Failed, fmt.Errorf("delete %s %q: %w", rep.Category, itemName(ev.Item), err))
			continue
		}
		res.Deleted = append(res.Deleted, ev)
		res.BytesFreed += ev.Item.Size
		xlog.Info("Storage reclaim deleted an item", "category", rep.Category, "item", ev.Item.ID,
			"reason", string(ev.Reason), "bytes", ev.Item.Size, "last_used", ev.Item.LastUsed)
		e.record(Event{Category: rep.Category, Item: ev.Item, Reason: ev.Reason})
	}
	return res, errors.Join(append(res.Failed, limitErr)...)
}

func (e *Enforcer) record(ev Event) {
	ev.Time = e.now()
	e.evMu.Lock()
	defer e.evMu.Unlock()
	if len(e.events) >= RecentEvents {
		e.events = slices.Delete(e.events, 0, len(e.events)-RecentEvents+1)
	}
	e.events = append(e.events, ev)
}

// Recent returns the last events, the newest first. At most RecentEvents are
// kept.
func (e *Enforcer) Recent() []Event {
	e.evMu.Lock()
	defer e.evMu.Unlock()
	out := slices.Clone(e.events)
	slices.Reverse(out)
	return out
}

// Start runs the background loop. Each round it reclaims every enabled
// category with no incoming write, which also applies the time to live. A
// round skips a category whose pre-write reclaim is still running. The wait
// follows the interval of the settings: a change restarts the wait with the
// new interval, so it applies at once and without a restart. Start does nothing when the loop already runs.
func (e *Enforcer) Start(ctx context.Context) {
	e.loopMu.Lock()
	defer e.loopMu.Unlock()
	if e.cancel != nil {
		return
	}
	ctx, e.cancel = context.WithCancel(ctx)
	e.done = make(chan struct{})
	go func(done chan struct{}) {
		defer close(done)
		for {
			if !e.wait(ctx) {
				return
			}
			e.RunOnce(ctx)
		}
	}(e.done)
}

func (e *Enforcer) interval() time.Duration {
	if iv := e.src.Interval(); iv > 0 {
		return iv
	}
	return DefaultInterval
}

// wait blocks for one interval and returns true, or returns false when ctx is
// done. It looks at the interval of the settings while it waits: when the
// interval changes, the wait starts again with the new one, so a change
// applies at once and not after the old interval.
func (e *Enforcer) wait(ctx context.Context) bool {
	iv := e.interval()
	timer := time.NewTimer(iv)
	defer timer.Stop()
	poll := time.NewTicker(e.pollEvery)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-poll.C:
			if now := e.interval(); now != iv {
				iv = now
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(iv)
			}
		}
	}
}

// Stop ends the background loop and waits for a running round to return.
func (e *Enforcer) Stop() {
	e.loopMu.Lock()
	cancel, done := e.cancel, e.done
	e.cancel, e.done = nil, nil
	e.loopMu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// RunOnce makes one background round: it reclaims every enabled category
// with no incoming write. A category that is busy is skipped. Errors are
// logged.
func (e *Enforcer) RunOnce(ctx context.Context) {
	for _, cat := range e.Registered() {
		if ctx.Err() != nil {
			return
		}
		c, lock, err := e.collector(cat)
		if err != nil {
			continue
		}
		if !e.src.Settings(cat).Enabled {
			continue
		}
		select {
		case lock <- struct{}{}:
		default:
			continue
		}
		func() {
			defer func() { <-lock }()
			if _, err := e.reclaimLocked(ctx, c, 0, true, nil); err != nil {
				var le *StorageLimitError
				if !errors.As(err, &le) { // limit errors are logged already
					xlog.Warn("Storage reclaim round failed", "category", cat, "error", err)
				}
			}
		}()
	}
}
