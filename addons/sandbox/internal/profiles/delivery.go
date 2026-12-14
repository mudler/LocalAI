package profiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/ociimage"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/atomicfile"
)

// The phases of the image of a profile.
const (
	PhaseIdle    = "idle"    // not on this host yet; the first use pulls it
	PhasePulling = "pulling" // being pulled and converted
	PhaseReady   = "ready"   // in the cache
	PhaseFailed  = "failed"  // the last pull failed
	PhaseAbsent  = "absent"  // this release has no image for the profile
)

// Defaults of Options.
const (
	DefaultWaitBudget  = 20 * time.Minute
	DefaultFailBackoff = 5 * time.Minute
	pullTimeout        = 45 * time.Minute
)

// Choice is what one call runs in: the profile, its image and the limits of
// its sandbox. Fallback says the profile the call asked for was not used, and
// Notice says why, in words for the model and the person.
type Choice struct {
	ID       string
	Image    string
	CPUs     int
	Memory   int64 // bytes; 0 means the backend default
	Disk     int64 // bytes; 0 means the backend default
	Pinned   bool  // the image is the previous one, by the administrator's pin
	Fallback bool
	Notice   string
	// Release, when set, ends the caller's claim on Image. Until then no sweep
	// deletes it. Call it once the sandbox that runs it is counted by InUse.
	Release func()
}

// Caps are limits the host sets for every sandbox, in MiB. Zero is no cap.
type Caps struct{ MemoryMiB, DiskMiB int }

// State is what the pages show about the image of one profile.
type State struct {
	ID          string  `json:"id"`
	Phase       string  `json:"phase"`
	Percent     int     `json:"percent,omitempty"`
	Error       string  `json:"error,omitempty"`
	HasPrevious bool    `json:"hasPrevious,omitempty"`
	Rev         string  `json:"rev,omitempty"` // contract.ImageRev of the image; custom only
	Image       string  `json:"-"`
	Fraction    float64 `json:"-"`
}

// Options configures a Delivery.
type Options struct {
	// DataDir holds the record of the digests (profiles-cache.json).
	DataDir  string
	Declared []contract.ExecutionProfile
	// Images are the image references of this release, by profile ID. A
	// profile without one is absent.
	Images Images
	// Cache returns the image cache of the active backend, or an error when
	// the backend has none (it then runs no profiles).
	Cache func() (sandbox.ImageCache, error)
	// ForgetOld is called for each old image the cache must drop, so it can
	// clear every backend's cache folder. Nil: the active cache only. After an
	// error the image stays pending and a later sweep calls it again.
	ForgetOld func(ctx context.Context, ref string) error
	// InUse returns the image references that running sandboxes use. They
	// are not deleted while they run.
	InUse                   func() map[string]bool
	WaitBudget, FailBackoff time.Duration
	Now                     func() time.Time
}

// record is what the add-on remembers of one profile: its digests, and the
// definition of a custom one.
type record struct {
	Current  string   `json:"current,omitempty"`
	Previous string   `json:"previous,omitempty"`
	Pending  []string `json:"pending,omitempty"` // old images still in use, to delete later
	// Custom is the definition of a custom profile, nil for a declared one.
	Custom *contract.ImageProfile `json:"custom,omitempty"`
}

type pull struct {
	progress *ociimage.Progress
	done     chan struct{}
	err      error
	failedAt time.Time
}

// Delivery gets the image of a profile onto the host: it pulls on first use
// with progress, pulls new digests ahead of use after an upgrade, keeps the
// current and the previous digest of each profile and deletes the older ones,
// and falls back to base when a profile cannot be had.
type Delivery struct {
	o    Options
	path string

	mu    sync.Mutex
	rec   map[string]record
	pulls map[string]*pull // by image reference
	// By cache key: claims counts the calls that may still boot an image, and
	// forgetting holds the deletions that run now, closed when they end.
	claims     map[string]int
	forgetting map[string]chan struct{}

	// The work in the background: pulls, sweeps and preparations. Close ends
	// ctx and waits for bg. closed is guarded by mu; bg grows only under it.
	ctx    context.Context
	cancel context.CancelFunc
	bg     sync.WaitGroup
	closed bool
}

// errClosed says the add-on is stopping.
var errClosed = errors.New("the add-on is stopping")

// New reads the record in DataDir.
func New(o Options) (*Delivery, error) {
	if o.WaitBudget <= 0 {
		o.WaitBudget = DefaultWaitBudget
	}
	if o.FailBackoff <= 0 {
		o.FailBackoff = DefaultFailBackoff
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Cache == nil {
		return nil, errors.New("profiles: a cache is required")
	}
	d := &Delivery{o: o, path: filepath.Join(o.DataDir, "profiles-cache.json"), rec: map[string]record{}, pulls: map[string]*pull{},
		claims: map[string]int{}, forgetting: map[string]chan struct{}{}}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	raw, err := os.ReadFile(d.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// A record that cannot be read is dropped: it only says what to delete.
		if json.Unmarshal(raw, &d.rec) != nil || d.rec == nil {
			d.rec = map[string]record{}
		}
	}
	return d, nil
}

// Close stops the pulls and preparations and waits for them and for the sweeps
// in the background, so that nothing writes to the data directory after it
// returns. A deletion that runs is not cancelled. It returns the error of ctx
// when that ends first; the work goes on then. No new work starts after Close.
func (d *Delivery) Close(ctx context.Context) error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.cancel()
	done := make(chan struct{})
	go func() { d.bg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// begin counts one piece of work that Close waits for. It is false after
// Close. The caller calls d.bg.Done when it is true.
func (d *Delivery) begin() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false
	}
	d.bg.Add(1)
	return true
}

func (d *Delivery) saveLocked() {
	raw, _ := json.Marshal(d.rec)
	if err := os.MkdirAll(d.o.DataDir, 0o700); err == nil {
		if err := atomicfile.Write(d.path, raw, 0o600); err != nil {
			xlog.Warn("sandbox: cannot save the image record", "error", err)
		}
	}
}

func (d *Delivery) declared(id string) (contract.ExecutionProfile, bool) {
	for _, p := range d.o.Declared {
		if p.ID == id {
			return p, true
		}
	}
	return contract.ExecutionProfile{}, false
}

// limits turns a profile and the host caps into the numbers of a Choice.
func limits(p contract.ExecutionProfile, caps Caps) (cpus int, mem, disk int64) {
	capped := func(v, c int) int {
		if c > 0 && (v == 0 || v > c) {
			return c
		}
		return v
	}
	return p.CPUs, int64(capped(p.MemoryMiB, caps.MemoryMiB)) << 20, int64(capped(p.DiskMiB, caps.DiskMiB)) << 20
}

// Resolve returns what a call that asked for profile id runs in. pin asks for
// the previous image of the profile when the add-on has one (the
// administrator's pin). It waits while the image is pulled, for at most the
// wait budget; the pages show the progress meanwhile (State). A profile that is
// missing, or whose image cannot be had, falls back to base with a notice. It
// fails only when base cannot be had either.
func (d *Delivery) Resolve(ctx context.Context, id string, pin bool, caps Caps) (Choice, error) {
	if id == "" {
		id = Base
	}
	c, err := d.resolve(ctx, id, pin, caps)
	if err == nil || id == Base {
		return c, err
	}
	reason := err.Error()
	xlog.Warn("sandbox: profile not usable, running base", "profile", id, "reason", reason)
	if _, ok := d.declared(id); !ok && !errors.Is(err, errNoProfile) {
		// The log above has the real error, which may name the image.
		switch {
		case errors.Is(err, errNoCache):
			reason = errNoCache.Error()
		case errors.Is(err, errStillPreparing), errors.Is(err, ctx.Err()):
			reason = errStillPreparing.Error() // the pull goes on without this call
		default:
			reason = customReason
		}
	}
	b, berr := d.resolve(ctx, Base, false, caps)
	if berr != nil {
		return Choice{}, fmt.Errorf("the %s profile could not be prepared (%s) and neither could base: %w", id, reason, berr)
	}
	b.Fallback = true
	b.Notice = fmt.Sprintf("[The %s sandbox profile is not available (%s), so this command ran in the base profile. Programs that only %s has are missing. Tell the user.]", id, reason, id)
	return b, nil
}

var (
	// errNoCache says the active backend keeps no images.
	errNoCache        = errors.New("this backend runs no custom profiles")
	errStillPreparing = errors.New("it is still being prepared")
)

func (d *Delivery) resolve(ctx context.Context, id string, pin bool, caps Caps) (Choice, error) {
	cache, cerr := d.o.Cache()
	hasCache := cerr == nil && cache != nil
	var (
		p                contract.ExecutionProfile
		declared, pinned bool
		ref, key         string
	)
	// One critical section reads the definition and claims its image, so that
	// no sweep comes between. It starts over after waiting for a deletion.
	d.mu.Lock()
	for {
		p, declared = d.declared(id)
		r := d.rec[id]
		if !declared {
			if r.Custom == nil {
				d.mu.Unlock()
				return Choice{}, errNoProfile
			}
			p = customProfile(*r.Custom)
		}
		if !hasCache {
			d.mu.Unlock()
			if !declared {
				return Choice{}, errNoCache
			}
			// The host backend has no images: the call runs on the host as it
			// always did, and the profile only names the limits it would have.
			cpus, mem, disk := limits(p, caps)
			return Choice{ID: id, CPUs: cpus, Memory: mem, Disk: disk}, nil
		}
		ref, pinned = d.currentLocked(id, r), false
		if ref == "" {
			d.mu.Unlock()
			if !declared {
				return Choice{}, errNoBaseImage
			}
			return Choice{}, errors.New("this release has no image for it")
		}
		if declared && pin && r.Previous != "" {
			ref, pinned = r.Previous, true
		}
		key = cacheKey(ref)
		// A pull starts only under a claim, so waiting here also keeps pulls
		// away from an entry that is being deleted.
		if deleted := d.forgetting[key]; deleted != nil {
			d.mu.Unlock()
			select {
			case <-deleted:
			case <-ctx.Done():
				return Choice{}, ctx.Err()
			}
			d.mu.Lock()
			continue
		}
		d.claims[key]++
		// A custom profile can be removed or changed while its image is pulled,
		// and the caller may stop waiting. The reference is marked now, so that
		// a sweep finds it then; while the definition wants it, it is kept.
		if !declared && r.Current != ref {
			r.pend(ref)
			d.rec[id] = r
			d.saveLocked()
		}
		d.mu.Unlock()
		break
	}
	release := sync.OnceFunc(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.claims[key]--; d.claims[key] == 0 {
			delete(d.claims, key)
		}
	})
	if err := d.ensure(ctx, cache, p.Title, ref); err != nil {
		release()
		return Choice{}, err
	}
	if !pinned {
		d.noteCurrent(ctx, cache, id, ref)
	}
	cpus, mem, disk := limits(p, caps)
	return Choice{ID: id, Image: ref, CPUs: cpus, Memory: mem, Disk: disk, Pinned: pinned, Release: release}, nil
}

// ensure makes ref ready in the cache, pulling it when needed. Callers of the
// same reference share one pull, which keeps going when a caller stops waiting.
func (d *Delivery) ensure(ctx context.Context, cache sandbox.ImageCache, title, ref string) error {
	if cache.ImageCached(ctx, ref) {
		return nil
	}
	pl, err := d.startPull(cache, ref)
	if err != nil {
		return err
	}
	budget := time.NewTimer(d.o.WaitBudget)
	defer budget.Stop()
	// Register the observer only for a live wait. In particular a cache hit,
	// failure in backoff or a background preparation has no tool indicator.
	var tick <-chan time.Time
	observe, _ := ctx.Value(waitObserverKey{}).(func(*contract.ToolProgress))
	last := -2
	report := func() {
		_, total := pl.progress.Bytes()
		percent := -1
		if total > 0 {
			percent = min(int(pl.progress.Fraction()*100), 99)
		}
		if percent == last {
			return
		}
		last = percent
		w := &contract.ToolProgress{Message: "Preparing the " + title + " image"}
		if percent >= 0 {
			w.Percent = &percent
		}
		observe(w)
	}
	if observe != nil && ctx.Err() == nil && !isDone(pl) {
		report()
		defer observe(nil)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-pl.done:
			return pl.err
		case <-ctx.Done():
			return ctx.Err()
		case <-budget.C:
			return fmt.Errorf("%w after %d minutes", errStillPreparing, int(d.o.WaitBudget.Minutes()))
		case <-tick:
			report()
		}
	}
}

// startPull returns the running pull of ref, or starts it. A pull that failed
// lately is not tried again until the backoff has passed: its error comes back
// at once, so a broken registry does not stall every call.
func (d *Delivery) startPull(cache sandbox.ImageCache, ref string) (*pull, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if pl, ok := d.pulls[ref]; ok {
		select {
		case <-pl.done:
			if pl.err == nil {
				break // it finished, yet the image is not cached any more: pull again
			}
			if d.o.Now().Sub(pl.failedAt) < d.o.FailBackoff {
				return nil, pl.err
			}
		default:
			return pl, nil
		}
	}
	if d.closed {
		return nil, errClosed
	}
	pl := &pull{progress: &ociimage.Progress{}, done: make(chan struct{})}
	d.pulls[ref] = pl
	d.bg.Add(1)
	go func() {
		defer d.bg.Done()
		defer close(pl.done)
		ctx, cancel := context.WithTimeout(ociimage.WithProgress(d.ctx, pl.progress), pullTimeout)
		defer cancel()
		if err := cache.PrepareImage(ctx, ref); err != nil {
			xlog.Warn("sandbox: image pull failed", "image", ref, "error", err)
			pl.err = fmt.Errorf("the image pull failed: %w", err)
			pl.failedAt = d.o.Now()
		}
	}()
	return pl, nil
}

// noteCurrent records that ref is the current image of a profile. When the
// current digest of a declared profile changed, the old current becomes the
// previous one, and the image that was previous before is deleted unless a
// sandbox still runs it. A custom profile keeps no previous image.
func (d *Delivery) noteCurrent(ctx context.Context, cache sandbox.ImageCache, id, ref string) {
	d.mu.Lock()
	r := d.rec[id]
	_, declared := d.declared(id)
	switch {
	case !declared && d.currentLocked(id, r) != ref:
		r.pend(ref) // removed or changed while it was pulled
	case r.Current == ref:
	case !declared:
		r.pend(r.Current)
		r.Current = ref
	default:
		if r.Previous != r.Current {
			r.pend(r.Previous)
		}
		if r.Current != "" {
			r.Previous = r.Current
		}
		r.Current = ref
	}
	d.rec[id] = r
	d.mu.Unlock()
	d.sweep(ctx, cache)
}

// Prepare warms one profile without creating a sandbox or falling back to base.
// Call from a background worker; a command arriving meanwhile joins the pull.
func (d *Delivery) Prepare(ctx context.Context, id string) {
	if !d.begin() {
		return
	}
	defer d.bg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(d.ctx, cancel)()
	c, err := d.resolve(ctx, id, false, Caps{})
	if err != nil {
		xlog.Warn("sandbox: could not prepare the image ahead of use", "profile", id, "error", err)
		return
	}
	if c.Release != nil {
		c.Release() // no sandbox follows
	}
}

// Prepull warms the owner's chosen default and refreshes changed images this
// host used before. A provider with no trusted startup hint does neither.
func (d *Delivery) Prepull(ctx context.Context, hint *contract.PreparationHint) {
	if hint == nil {
		return
	}
	cache, err := d.o.Cache()
	if err != nil || cache == nil {
		return
	}
	def := hint.Default
	if def != "" && d.o.Images[def] == "" {
		def = Base
	} // release has no image for its default
	if slices.Contains(hint.Eligible, def) {
		d.Prepare(ctx, def)
	}
	d.mu.Lock()
	var ids []string
	for id, r := range d.rec {
		// Only images of the release: a custom one waits for its first use.
		if image := d.o.Images[id]; id != def && slices.Contains(hint.Eligible, id) && r.Current != "" && image != "" && r.Current != image {
			ids = append(ids, id)
		}
	}
	d.mu.Unlock()
	for _, id := range ids {
		d.Prepare(ctx, id)
	}
}

// Status returns the state of the image of each profile Known returns.
func (d *Delivery) Status(ctx context.Context) []State {
	cache, cerr := d.o.Cache()
	d.mu.Lock()
	defer d.mu.Unlock()
	known := d.knownLocked()
	out := make([]State, 0, len(known))
	for _, p := range known {
		r := d.rec[p.ID]
		ref := d.currentLocked(p.ID, r)
		st := State{ID: p.ID, Phase: PhaseIdle, Image: ref, HasPrevious: r.Previous != ""}
		_, declared := d.declared(p.ID)
		if !declared {
			st.Rev, st.HasPrevious = contract.ImageRev(r.Custom.Image), false
		}
		switch pl, pulling := d.pulls[ref]; {
		case !declared && (cerr != nil || cache == nil):
			st.Phase = PhaseAbsent // this backend runs no custom profiles
		case !declared && ref == "":
			st.Phase, st.Error = PhaseFailed, errNoBaseImage.Error()
		case ref == "":
			st.Phase = PhaseAbsent
		case cerr != nil || cache == nil:
			st.Phase = PhaseReady // nothing to pull: the host backend runs commands as they are
		case pulling && !isDone(pl):
			st.Phase, st.Fraction = PhasePulling, pl.progress.Fraction()
			st.Percent = min(int(st.Fraction*100), 99)
		case cache.ImageCached(ctx, ref):
			st.Phase = PhaseReady
		case pulling && pl.err != nil:
			st.Phase, st.Error = PhaseFailed, pl.err.Error()
		}
		out = append(out, st)
	}
	return out
}

func isDone(p *pull) bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}
