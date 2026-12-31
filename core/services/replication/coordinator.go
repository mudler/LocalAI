// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/xlog"
)

type Discover func(context.Context) ([]Provider, error)

type Progress struct {
	files            fileIndex
	LastAttempt      time.Time `json:"last_attempt"`
	LastSuccess      time.Time `json:"last_success"`
	UnprotectedSince time.Time `json:"unprotected_since"`
	LastError        string    `json:"last_error,omitempty"`
	Receipt          *Receipt  `json:"receipt,omitempty"`
	Sent             int64     `json:"sent"`
	Position         string    `json:"position,omitempty"`
	Running          bool      `json:"running"`
}

type Row struct {
	Dataset
	Policy Policy `json:"policy"`
	Progress
}

type Status struct {
	Configured     bool      `json:"configured"`
	Settings       Settings  `json:"settings"`
	Datasets       []Row     `json:"datasets"`
	WriteBlocked   bool      `json:"write_blocked"`
	Error          string    `json:"error,omitempty"`
	Revision       uint64    `json:"revision"`
	LastActivation time.Time `json:"last_activation"`
}

type savedState struct {
	Settings         Settings            `json:"settings"`
	Revision         uint64              `json:"revision"`
	Progress         map[string]Progress `json:"progress"`
	DiscoveryFailure time.Time           `json:"discovery_failure"`
	CatalogFailure   time.Time           `json:"catalog_failure"`
	LastActivation   time.Time           `json:"last_activation"`
}

type Coordinator struct {
	mu               sync.RWMutex
	target           Target
	discover         Discover
	path             string
	state            savedState
	providers        map[string]Provider
	running          map[string]bool
	pending          map[string]string
	dirty            map[string]changedPaths
	cancel           map[string]context.CancelFunc
	activate         chan struct{}
	revisions        map[string]string
	now              func() time.Time
	warning          string
	wake             chan string
	required, normal chan struct{}
}

func New(dir string, target Target, discover Discover) (*Coordinator, error) {
	if dir == "" || discover == nil || target == nil {
		return nil, ErrInvalid
	}
	if err := fsperm.MkdirAll(dir); err != nil {
		return nil, err
	}
	c := &Coordinator{
		path: filepath.Join(dir, "state.json"), target: target, discover: discover,
		running: map[string]bool{}, pending: map[string]string{}, cancel: map[string]context.CancelFunc{}, revisions: map[string]string{},
		dirty:    make(map[string]changedPaths),
		now:      func() time.Time { return time.Now().UTC() },
		activate: make(chan struct{}, 1), wake: make(chan string, 2),
		required: make(chan struct{}, 2), normal: make(chan struct{}, 2),
	}
	c.state.Settings = Settings{GraceSeconds: 900, VerifyHours: 24, Policies: map[string]Policy{}}
	c.state.Progress = map[string]Progress{}
	b, err := os.ReadFile(c.path)
	if err == nil {
		if json.Unmarshal(b, &c.state) != nil || !validSettings(c.state.Settings) || c.state.Progress == nil {
			return nil, errors.New("invalid replication state")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err = c.refresh(context.Background()); err != nil {
		// A previously configured primary can still serve reads and the
		// recovery controls when a mount is down at startup. A fresh
		// installation must correct its source paths before pairing.
		if len(b) == 0 || len(c.state.Settings.Policies) == 0 {
			return nil, err
		}
		c.providers = make(map[string]Provider)
		for id, p := range c.state.Settings.Policies {
			if p.Mode != Off {
				c.providers[id] = c.missing(id, p)
			}
		}
		xlog.Warn("starting with replication discovery unavailable", "reason", errorSummary(err))
	}
	// Reconfirm the receiver at startup even for long-interval datasets.
	c.invalidate()
	return c, nil
}

func validSettings(s Settings) bool {
	if s.GraceSeconds < 0 || s.GraceSeconds > 604800 || s.VerifyHours < 0 || s.VerifyHours > 8760 || s.Policies == nil {
		return false
	}
	for id, p := range s.Policies {
		if !safeID(id) || validatePolicy(Dataset{ID: id, Modes: []string{Off, Inventory, Selected, Full, External}}, p) != nil {
			return false
		}
	}
	return true
}

func (c *Coordinator) save() error {
	return atomicfile.WriteJSON(c.path, c.state, 0600)
}

func (c *Coordinator) refresh(ctx context.Context) error {
	list, err := c.discover(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	found := make(map[string]Provider, len(list))
	if len(list) > 16384 {
		err = errors.New("too many replication datasets")
	}
	if err == nil {
		for _, p := range list {
			d := p.Dataset()
			if !safeID(d.ID) || !validID.MatchString(d.Format) || d.Version == 0 || found[d.ID] != nil || validatePolicy(d, d.Default) != nil {
				err = fmt.Errorf("invalid or duplicate dataset %q", d.ID)
				break
			}
			found[d.ID] = p
		}
	}
	if err != nil {
		return c.discoveryError("dataset discovery failed", err)
	}
	// A vanished mount or a missing provider is not an instruction to drop a
	// required backup. Keep it visible until the administrator turns it off.
	for id, p := range c.state.Settings.Policies {
		if found[id] != nil || p.Mode == Off {
			continue
		}
		found[id] = c.missing(id, p)
	}
	// Resolve dependencies independently of discovery order. A new company
	// must not start replicating after its owner dataset has been disabled.
	policies, err := resolvePolicies(found, c.state.Settings.Policies)
	if err != nil {
		return c.discoveryError("invalid saved replication policy", err)
	}
	c.warning = ""
	changed := !c.state.DiscoveryFailure.IsZero() || len(policies) != len(c.state.Settings.Policies) || (c.providers != nil && len(found) != len(c.providers))
	c.state.Settings.Policies = policies
	c.state.DiscoveryFailure = time.Time{}
	for id, p := range found {
		if prev := c.providers[id]; prev != nil {
			_, wasMissing := prev.(*missingSource)
			_, missing := p.(*missingSource)
			if wasMissing != missing || !reflect.DeepEqual(prev.Dataset(), p.Dataset()) {
				changed = true
			}
		}
		if last := c.state.Progress[id].Receipt; last != nil && (last.Version != p.Dataset().Version || last.Format != p.Dataset().Format) {
			c.state.Progress[id] = Progress{UnprotectedSince: c.now()}
			changed = true
		}
		if c.state.Settings.Enabled && c.state.Settings.Policies[id].Mode != Off && c.state.Progress[id].LastSuccess.IsZero() && c.state.Progress[id].UnprotectedSince.IsZero() {
			c.state.Progress[id] = Progress{UnprotectedSince: c.now()}
			changed = true
		}
	}
	c.providers = found
	if changed {
		c.state.LastActivation = time.Time{}
		c.invalidate()
		c.queueActivation()
		c.state.Revision++
		return c.save()
	}
	return nil
}

func (c *Coordinator) missing(id string, p Policy) *missingSource {
	d := dataset(id, id, p.Required, p.IntervalSeconds)
	d.Modes = []string{Off, p.Mode}
	d.Default = p
	if last := c.state.Progress[id].Receipt; last != nil {
		d.Format, d.Version = last.Format, last.Version
	}
	return &missingSource{info: d}
}

func (c *Coordinator) discoveryError(warning string, err error) error {
	if c.state.DiscoveryFailure.IsZero() {
		c.state.DiscoveryFailure = c.now()
		c.state.Revision++
		c.invalidate()
	}
	c.warning = warning
	return errors.Join(err, c.save())
}

func resolvePolicies(found map[string]Provider, prior map[string]Policy) (map[string]Policy, error) {
	policies := maps.Clone(prior)
	visiting := make(map[string]bool, len(found))
	var resolve func(string) error
	resolve = func(id string) error {
		if cycle, ok := visiting[id]; ok {
			if cycle {
				return fmt.Errorf("replication dependency cycle at %s", id)
			}
			return nil
		}
		provider := found[id]
		if provider == nil {
			return fmt.Errorf("missing replication dependency %s", id)
		}
		visiting[id] = true
		d := provider.Dataset()
		p, exists := policies[id]
		if !exists {
			p = d.Default
		}
		for _, dep := range d.Dependencies {
			if err := resolve(dep); err != nil {
				return err
			}
			if p.Mode != Off && (policies[dep].Mode == Off || policies[dep].Mode == External) {
				if exists {
					return fmt.Errorf("%s requires %s", id, dep)
				}
				p.Mode = Off
				p.Required = false
			}
		}
		if err := validatePolicy(d, p); err != nil {
			return err
		}
		visiting[id] = false
		policies[id] = p
		return nil
	}
	for id := range found {
		if err := resolve(id); err != nil {
			return nil, err
		}
	}
	return policies, nil
}

func copySettings(s Settings) Settings {
	s.Policies = maps.Clone(s.Policies)
	for id, p := range s.Policies {
		p.Paths = slices.Clone(p.Paths)
		s.Policies[id] = p
	}
	return s
}

func (c *Coordinator) Status() Status {
	if c == nil {
		return Status{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := Status{Configured: true, LastActivation: c.state.LastActivation, Settings: copySettings(c.state.Settings), Revision: c.state.Revision, WriteBlocked: c.blocked(), Error: c.warning}
	if out.Error == "" && !c.state.CatalogFailure.IsZero() {
		out.Error = "cannot publish recovery set"
	}
	for id, provider := range c.providers {
		progress := c.state.Progress[id]
		if progress.Receipt != nil {
			receipt := *progress.Receipt
			progress.Receipt = &receipt
		}
		progress.Running = c.running[id]
		d := provider.Dataset()
		d.Modes = slices.Clone(d.Modes)
		d.Default.Paths = slices.Clone(d.Default.Paths)
		d.Dependencies = slices.Clone(d.Dependencies)
		out.Datasets = append(out.Datasets, Row{d, out.Settings.Policies[id], progress})
	}
	slices.SortFunc(out.Datasets, func(a, b Row) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}

var ErrConflict = errors.New("replication settings changed, reload and retry")

func (c *Coordinator) Configure(s Settings, revision uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if revision != c.state.Revision {
		return ErrConflict
	}
	s = copySettings(s)
	if !validSettings(s) {
		return ErrInvalid
	}
	for id, p := range s.Policies {
		if c.providers[id] == nil && (p.Mode != Off || c.state.Settings.Policies[id].Mode != Off) {
			return ErrInvalid
		}
	}
	// Keep explicit opt-outs for datasets that are absent for a while.
	for id, p := range c.state.Settings.Policies {
		if _, ok := s.Policies[id]; !ok {
			s.Policies[id] = p
		}
	}
	var err error
	if s.Policies, err = resolvePolicies(c.providers, s.Policies); err != nil {
		return err
	}
	old := c.state
	c.state.Progress = maps.Clone(old.Progress)
	for id, p := range s.Policies {
		prev := old.Settings.Policies[id]
		if !s.Enabled || p.Mode == Off {
			delete(c.state.Progress, id)
		} else if !old.Settings.Enabled || p.Mode != prev.Mode || !slices.Equal(p.Paths, prev.Paths) {
			c.state.Progress[id] = Progress{UnprotectedSince: c.now()}
		} else if p.Continuous != prev.Continuous {
			// Keep the last recoverable point while the new strategy seeds.
			r := c.state.Progress[id]
			r.files = nil
			c.state.Progress[id] = r
		}
	}
	if !s.Enabled {
		c.state.CatalogFailure = time.Time{}
	}
	// Even a successful previous set may cover a different selection.
	c.state.LastActivation = time.Time{}
	c.state.Settings = s
	c.state.Revision++
	if err := c.save(); err != nil {
		c.state = old
		return err
	}
	c.invalidate()
	c.queueActivation()
	if old.Settings.ProtectWrites && (!s.ProtectWrites || !s.Enabled) {
		xlog.Warn("replication write protection disabled by administrator")
	}
	c.notify("schedule")
	return nil
}

// Blocked is checked at admission, without waiting for a network timeout.
// The deadline survives restarts. Datasets without new content are confirmed
// by contacting the receiver, not by trusting a local last-modified time.
func (c *Coordinator) Blocked() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.blocked()
}

func (c *Coordinator) blocked() bool {
	s := c.state.Settings
	if !s.Enabled || !s.ProtectWrites {
		return false
	}
	now := c.now()
	expired := func(t time.Time) bool {
		return !t.IsZero() && !now.Before(t.Add(time.Duration(s.GraceSeconds)*time.Second))
	}
	for id, p := range s.Policies {
		if !p.Required || p.Mode == Off {
			continue
		}
		if expired(c.state.DiscoveryFailure) || expired(c.state.CatalogFailure) {
			return true
		}
		state := c.state.Progress[id]
		since := state.UnprotectedSince
		if !state.LastSuccess.IsZero() {
			interval := scanInterval(p, c.providers[id])
			due := state.LastSuccess.Add(interval)
			if since.IsZero() || due.Before(since) {
				// With zero grace, a failed attempt blocks immediately. Allow a
				// healthy in-flight poll to complete before treating silence as failure.
				if s.GraceSeconds > 0 || (since.IsZero() && now.Sub(due) > interval) {
					since = due
				}
			}
		}
		if expired(since) {
			return true
		}
	}
	return false
}

func (c *Coordinator) notify(action string) {
	select {
	case c.wake <- action:
	default:
	}
}

// Trigger queues an operator request without holding a web request open for
// a large model transfer. Change callbacks coalesce into the scheduled scan.
func (c *Coordinator) Trigger(action string) error {
	if action != "sync" && action != "verify" {
		return ErrInvalid
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.state.Settings.Enabled {
		return errors.New("replication is disabled")
	}
	select {
	case c.wake <- action:
		return nil
	default:
		return errors.New("replication is already queued")
	}
}

func (c *Coordinator) History(ctx context.Context, dataset string) ([]Receipt, error) {
	if !safeID(dataset) {
		return nil, ErrInvalid
	}
	return c.target.History(ctx, dataset)
}

// Subscribe only to enabled sources and replace subscriptions when
// discovery or a policy changes. Events during a capture coalesce into one
// follow-up scan, even if the wake channel already has work.
func (c *Coordinator) subscribe(ctx context.Context, wg *sync.WaitGroup, rev uint64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if rev != c.state.Revision || !c.state.Settings.Enabled || !c.state.DiscoveryFailure.IsZero() {
		return
	}
	for id, p := range c.providers {
		src, ok := p.(ChangeSource)
		tree, local := p.(treeSource)
		policy := c.state.Settings.Policies[id]
		if policy.Mode == Off || (!ok && !(local && policy.Continuous)) {
			continue
		}
		wg.Go(func() {
			changed := func(paths changedPaths) {
				c.mu.Lock()
				defer c.mu.Unlock()
				if rev != c.state.Revision || ctx.Err() != nil {
					return
				}
				if len(paths) > 0 {
					if c.dirty[id] == nil {
						c.dirty[id] = make(changedPaths)
					}
					for name := range paths {
						c.dirty[id].add(name)
					}
				}
				if c.pending[id] == "" {
					c.pending[id] = "change:" + id
					c.notify("schedule")
				}
			}
			if local && policy.Continuous {
				watchChanges(ctx, tree.roots(), changed)
				return
			}
			if err := src.Subscribe(ctx, func() { changed(nil) }); err != nil && ctx.Err() == nil {
				xlog.Warn("replication change subscription ended", "dataset", id, "reason", errorSummary(err))
			}
		})
	}
}

func (c *Coordinator) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.activate:
				if err := c.publishSet(ctx); err != nil && ctx.Err() == nil {
					xlog.Warn("cannot publish replication set", "reason", errorSummary(err))
				}
			}
		}
	})
	var subscribed uint64
	var stopWatching context.CancelFunc
	var wal *walPool
	defer func() {
		if stopWatching != nil {
			stopWatching()
			wal.close()
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	refresh := time.NewTicker(30 * time.Second)
	defer refresh.Stop()
	action := "schedule"
	blocked := false
	for {
		if next := c.Blocked(); next != blocked {
			blocked = next
			if blocked {
				xlog.Warn("pausing new writes because required replication is overdue")
			} else {
				xlog.Info("replication admission resumed")
			}
		}
		if action == "sync" || action == "verify" {
			_ = c.refresh(ctx)
		}
		c.mu.RLock()
		revision := c.state.Revision
		c.mu.RUnlock()
		if stopWatching == nil || subscribed != revision {
			if stopWatching != nil {
				stopWatching()
				wal.close()
			}
			watch, cancel := context.WithCancel(ctx)
			wal = c.newWALPool(watch)
			stopWatching = cancel
			subscribed = revision
			c.subscribe(watch, &wg, revision)
		}
		if action != "refresh" {
			jobs := c.schedule(action, wal)
			for _, job := range jobs {
				wg.Go(func() { _ = job(ctx) })
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			action = "schedule"
		case action = <-c.wake:
		case <-refresh.C:
			action = "refresh"
			if err := c.refresh(ctx); err != nil && ctx.Err() == nil {
				xlog.Error("replication discovery failed", "reason", errorSummary(err))
			}
			// Retry a failed activation even if every dataset is disabled
			// or the next scheduled transfer is hours away.
			c.mu.RLock()
			if !c.state.CatalogFailure.IsZero() {
				c.queueActivation()
			}
			c.mu.RUnlock()
		}
	}
}

// Sync is the synchronous equivalent used by the offline command.
func (c *Coordinator) Sync(ctx context.Context) error {
	if err := c.refresh(ctx); err != nil {
		return err
	}
	var errs []error
	for _, job := range c.jobs("sync") {
		if err := job(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	// A one-time backup has no background retry. Even an optional failure
	// should leave its predecessor intact until the operator retries.
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return c.publishSet(ctx)
}

type job func(context.Context) error

// Separate concurrency limits prevent an initial transfer of large assets
// from starving accounts and add-on recovery points.
func (c *Coordinator) jobs(action string) []job {
	return c.schedule(action, nil)
}

func (c *Coordinator) schedule(action string, wal *walPool) []job {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.state.Settings.Enabled || !c.state.DiscoveryFailure.IsZero() {
		return nil
	}
	s := c.state.Settings
	now := c.now()
	var out []job
	for id, provider := range c.providers {
		policy := s.Policies[id]
		prior := c.state.Progress[id]
		if policy.Mode == Off {
			continue
		}
		if c.running[id] {
			if action == "verify" || (action == "sync" && c.pending[id] != "verify") {
				c.pending[id] = action
			}
			continue
		}
		op := action
		if next := c.pending[id]; next != "" {
			delete(c.pending, id)
			if op == "schedule" || next == "verify" {
				op = next
			}
		}
		if op != "schedule" && op != "sync" && op != "verify" && op != "change:"+id {
			continue
		}
		interval := scanInterval(policy, provider)
		if policy.Continuous && prior.LastError != "" {
			interval = min(interval, 5*time.Second)
		}
		if op == "schedule" && !prior.LastAttempt.IsZero() && now.Sub(prior.LastAttempt) < interval {
			continue
		}
		c.running[id] = true
		revision := c.state.Revision
		current := c.revisions[id]
		// Only this job owns the previous index. Notifications during
		// capture accumulate separately for the next job.
		if paths := c.dirty[id]; len(paths) > 0 {
			current = ""
			if paths[""] {
				prior.files = nil
			} else {
				for name := range paths {
					delete(prior.files, name)
				}
			}
			delete(c.dirty, id)
		}
		prior.LastAttempt = now
		c.state.Progress[id] = prior
		verify := op == "verify" || (s.VerifyHours > 0 && prior.Receipt != nil && now.Sub(prior.Receipt.Verified) >= time.Duration(s.VerifyHours)*time.Hour)
		queue := c.normal
		if policy.Required {
			queue = c.required
		}
		out = append(out, func(ctx context.Context) error {
			defer func() { c.mu.Lock(); delete(c.running, id); delete(c.cancel, id); c.mu.Unlock() }()
			select {
			case queue <- struct{}{}:
				defer func() { <-queue }()
			case <-ctx.Done():
				return ctx.Err()
			}
			c.mu.Lock()
			if revision != c.state.Revision {
				c.mu.Unlock()
				return ErrConflict
			}
			work, cancel := context.WithCancel(ctx)
			c.cancel[id] = cancel
			c.mu.Unlock()
			defer cancel()
			next, hash, err := c.replicate(work, provider, policy, prior, current, op == "sync", verify, wal)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if revision != c.state.Revision {
				return ErrConflict
			}
			if err != nil {
				next = prior
				if next.UnprotectedSince.IsZero() {
					next.UnprotectedSince = prior.LastAttempt
				}
				next.LastError = errorSummary(err)
				delete(c.revisions, id)
			} else {
				next.LastSuccess = c.now()
				// A durable receipt alone is not the recovery set. Keep the
				// admission timer until the receiver acknowledges membership.
				next.UnprotectedSince = c.state.Progress[id].UnprotectedSince
				c.revisions[id] = hash
			}
			c.state.Progress[id] = next
			if saveErr := c.save(); saveErr != nil {
				c.warning = "cannot persist replication progress"
				if c.state.DiscoveryFailure.IsZero() {
					c.state.DiscoveryFailure = c.now()
				}
				return errors.Join(err, saveErr)
			}
			if err == nil {
				c.queueActivation()
			}
			return err
		})
	}
	return out
}

// Keep local paths, SQL text and credential-bearing URLs out of the admin
// status, assistant tools, and durable progress records.
func errorSummary(err error) string {
	switch {
	case errors.Is(err, errWAL):
		return errWAL.Error()
	case errors.Is(err, ErrUnsupported):
		return "incompatible format"
	case errors.Is(err, ErrMissing):
		return "missing object"
	case errors.Is(err, ErrCorrupt):
		return "integrity check failed"
	case errors.Is(err, ErrInvalid):
		return "invalid capture"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		return "source file missing"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errContact):
		return errContact.Error()
	case errors.Is(err, errPairing):
		return errPairing.Error()
	default:
		return "replication failed"
	}
}

type RevisionSource interface {
	Revision(context.Context) (string, error)
}

func (c *Coordinator) replicate(ctx context.Context, source Provider, p Policy, prior Progress, revision string, force, verify bool, wal *walPool) (Progress, string, error) {
	result := Progress{LastAttempt: prior.LastAttempt}
	if p.Mode == External {
		monitor, ok := source.(Monitor)
		if !ok {
			return result, "", ErrUnsupported
		}
		position, err := monitor.Check(ctx)
		result.Position = position
		return result, "", err
	}
	if tree, ok := source.(treeSource); ok && prior.Receipt != nil && prior.Receipt.Files > 0 {
		// An add-on may create its data directory lazily. Once populated,
		// its disappearance must not publish an empty replacement.
		if roots := tree.roots(); len(roots) == 1 && roots[0].Optional {
			if _, err := os.Lstat(roots[0].Dir); err != nil {
				return result, "", err
			}
		}
	}
	id := source.Dataset().ID
	var hash string
	if r, ok := source.(RevisionSource); ok {
		var err error
		hash, err = r.Revision(ctx)
		if err != nil {
			return result, "", err
		}
	}
	var point Receipt
	var err error
	if !force && !verify && hash != "" && hash == revision && prior.Receipt != nil && prior.LastError == "" {
		point, err = c.target.Latest(ctx, id)
		if err == nil && point.ID == prior.Receipt.ID {
			if !point.samePoint(*prior.Receipt) || point.Verified.Before(prior.Receipt.Verified) {
				return result, "", ErrCorrupt
			}
			result.Receipt = &point
			result.files = prior.files
			return result, hash, nil
		}
		if err != nil && !errors.Is(err, ErrMissing) {
			return result, "", err
		}
	}
	result.files = make(fileIndex)
	if force || verify || prior.LastError != "" {
		prior.files = nil
	}
	point, result.Sent, err = publish(ctx, c.target, source, p, prior.files, result.files, wal)
	if err == nil && verify {
		confirmed, checkErr := c.target.Verify(ctx, id, point.ID)
		if checkErr == nil && (!point.samePoint(confirmed) || confirmed.Verified.Before(point.Verified)) {
			return result, "", ErrCorrupt
		}
		point, err = confirmed, checkErr
	}
	if err == nil {
		result.Receipt = &point
	}
	return result, hash, err
}

// Called under the coordinator lock. An in-flight capture may already have
// sent chunks, but cannot enroll a point after its policy has been revoked.
func (c *Coordinator) invalidate() {
	for _, cancel := range c.cancel {
		cancel()
	}
	clear(c.revisions)
	clear(c.pending)
	clear(c.dirty)
	for id, p := range c.state.Progress {
		p.LastAttempt = time.Time{}
		c.state.Progress[id] = p
	}
}

func (c *Coordinator) queueActivation() {
	select {
	case c.activate <- struct{}{}:
	default:
	}
}

func (c *Coordinator) publishSet(ctx context.Context) error {
	c.mu.RLock()
	if !c.state.Settings.Enabled || !c.state.DiscoveryFailure.IsZero() {
		c.mu.RUnlock()
		return nil
	}
	revision := c.state.Revision
	set := RecoverySet{Protocol: Protocol, Points: make(map[string]string)}
	waiting := false
	for id := range c.providers {
		p := c.state.Settings.Policies[id]
		if p.Mode == Off {
			continue
		}
		r := c.state.Progress[id]
		if p.Mode == External && (!p.Required || !r.LastSuccess.IsZero()) {
			set.External = append(set.External, id)
		} else if r.Receipt != nil {
			set.Points[id] = r.Receipt.ID
		} else if p.Required {
			// The first complete set is still in flight. The individual
			// providers own the grace timers for outstanding points.
			c.mu.RUnlock()
			return nil
		} else {
			waiting = true
		}
	}
	c.mu.RUnlock()
	if waiting && len(set.Points) == 0 && len(set.External) == 0 {
		return nil
	}
	slices.Sort(set.External)
	timeout, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := c.target.Activate(timeout, set)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if revision != c.state.Revision {
		return ErrConflict
	}
	if err != nil {
		if c.state.CatalogFailure.IsZero() {
			c.state.CatalogFailure = c.now()
		}
	} else {
		c.state.CatalogFailure = time.Time{}
		c.state.LastActivation = c.now()
		for id, r := range c.state.Progress {
			if r.UnprotectedSince.IsZero() || r.LastError != "" || r.LastSuccess.IsZero() {
				continue
			}
			if (r.Receipt != nil && set.Points[id] == r.Receipt.ID) || slices.Contains(set.External, id) {
				r.UnprotectedSince = time.Time{}
				c.state.Progress[id] = r
			}
		}
	}
	if saveErr := c.save(); saveErr != nil {
		c.warning = "cannot persist replication progress"
		if c.state.DiscoveryFailure.IsZero() {
			c.state.DiscoveryFailure = c.now()
		}
		return errors.Join(err, saveErr)
	}
	return err
}

type missingSource struct{ info Dataset }

func (p *missingSource) Dataset() Dataset                              { return p.info }
func (p *missingSource) Capture(context.Context, Policy, Writer) error { return fs.ErrNotExist }
