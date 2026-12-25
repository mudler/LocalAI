// Package diskreclaim frees space that LocalAI itself owns when the disk of a
// node runs low, before the disk prompt cache has to pause.
//
// It works in tiers, from the cheapest to lose to the most expensive:
//
//  1. staging: abandoned partial downloads and staging directories;
//  2. prompt_cache: entries of the disk prompt cache, expired ones first, then
//     the least recently used;
//  3. backends: previous builds of backends that an upgrade or a failed start
//     left next to the live backend;
//  4. staged_models: on a distributed worker only, the least recently used
//     copies of models that the worker fetched from a frontend or a shared
//     store, never one that is loaded, pinned or busy, and never in a
//     directory that may be shared. The models an administrator installed are
//     the only copy, so no tier ever deletes them.
//
// A tier is a Source. A Source lists what it may delete, in the order to
// delete it, and never lists what is in use. The Reclaimer runs the tiers in
// order and stops as soon as the free space is above the low watermark plus a
// margin. Nothing outside the directories that a Source owns is ever touched.
package diskreclaim

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// Tier names a group of things the reclaimer may delete.
type Tier string

// The tiers, in the order the reclaimer runs them.
const (
	TierStaging      Tier = "staging"
	TierPromptCache  Tier = "prompt_cache"
	TierBackends     Tier = "backends"
	TierStagedModels Tier = "staged_models"
)

// Tiers lists the tiers in the order the reclaimer runs them.
var Tiers = []Tier{TierStaging, TierPromptCache, TierBackends, TierStagedModels}

// ErrSkipped is what Source.Delete wraps when it leaves an item alone because
// the item is in use now. The item is not counted as freed and is not an
// error.
var ErrSkipped = errors.New("diskreclaim: item is in use, it was not deleted")

// ErrDisabled means the reclaimer is switched off.
var ErrDisabled = errors.New("diskreclaim: the reclaimer is switched off")

// ErrBusy means another run is going on.
var ErrBusy = errors.New("diskreclaim: a run is already going on")

// Candidate is one thing a Source may delete.
type Candidate struct {
	Tier Tier `json:"tier"`
	// ID names the thing for people: a path relative to the directory the
	// Source owns, or a model name. It never holds an absolute path.
	ID string `json:"id"`
	// Size is what deleting it frees, in bytes.
	Size     int64     `json:"size"`
	LastUsed time.Time `json:"last_used"`
	// Reason says why it is a candidate, for the log and the report.
	Reason string `json:"reason"`
	// Ref is the handle of the Source, given back to Delete. It is not part of
	// the report.
	Ref any `json:"-"`
}

// Source is one tier.
type Source interface {
	Tier() Tier
	// Candidates lists what the tier may delete, in the order to delete it.
	// It leaves out everything that is in use or protected.
	Candidates(ctx context.Context) ([]Candidate, error)
	// Delete removes one candidate. It looks again that the candidate is not
	// in use, and returns an error that wraps ErrSkipped when it is. A
	// candidate that is already gone is not an error.
	Delete(ctx context.Context, c Candidate) error
}

// Settings are the switches of the reclaimer. They are read at each run.
type Settings struct {
	// Enabled switches the whole reclaimer on or off.
	Enabled bool
	// DryRun makes the automatic runs only log what they would delete.
	DryRun bool
}

// Disk is what the reclaimer needs to know about the disk.
type Disk struct {
	// Free is the free space now, Low the low watermark, in bytes.
	Free, Low uint64
}

// Margin is the room the reclaimer wants above the low watermark, so that the
// cache does not flip back to paused with the next write: a tenth of the low
// watermark, at least 1 GiB.
func Margin(low uint64) uint64 { return max(low/10, uint64(1)<<30) }

// Reclaimer runs the tiers.
type Reclaimer struct {
	// Sources are the tiers, in any order; Run sorts them by Tiers.
	Sources []Source
	// Settings gives the switches. Nil: enabled, no dry run.
	Settings func() Settings
	// Disk reads the free space and the low watermark. ok is false when the
	// disk cannot be read: the reclaimer then does nothing.
	Disk func() (d Disk, ok bool)
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// OnRun, when set, is called after each run that looked at the disk with
	// its report.
	OnRun func(Report)

	mu   sync.Mutex
	last *Report

	srcMu sync.RWMutex
}

// Add appends tiers. It is safe while the reclaimer runs: a worker adds its
// staged models tier after the node has started.
func (r *Reclaimer) Add(src ...Source) {
	r.srcMu.Lock()
	defer r.srcMu.Unlock()
	r.Sources = append(r.Sources, src...)
}

// RunOptions say how one run differs from the automatic one.
type RunOptions struct {
	// Manual marks a run that an administrator asked for. The DryRun
	// setting does not apply to it: DryRun here does.
	Manual bool
	// DryRun lists what would be deleted and deletes nothing. Used with
	// Manual only; an automatic run takes it from the settings.
	DryRun bool
}

// Item is one line of a report.
type Item struct {
	Candidate
	// Deleted is true when the item was removed. In a dry run it is false.
	Deleted bool `json:"deleted"`
	// Error is why a deletion failed, when it did.
	Error string `json:"error,omitempty"`
}

// TierSummary is what one tier did.
type TierSummary struct {
	Tier  Tier  `json:"tier"`
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// Skipped says why the tier did not run.
	Skipped string `json:"skipped,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Report is the outcome of one run.
type Report struct {
	At     time.Time `json:"at"`
	DryRun bool      `json:"dry_run"`
	Manual bool      `json:"manual"`
	// FreeBefore, FreeAfter, Low and Target are bytes. Target is the free
	// space the run aims for: Low plus the margin.
	FreeBefore uint64 `json:"free_before"`
	FreeAfter  uint64 `json:"free_after"`
	Low        uint64 `json:"low"`
	Target     uint64 `json:"target"`
	// Freed is what was (or in a dry run would be) freed.
	Freed int64 `json:"freed"`
	// Met is true when the free space reached the target.
	Met   bool          `json:"met"`
	Tiers []TierSummary `json:"tiers"`
	Items []Item        `json:"items"`
}

func (r *Reclaimer) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Reclaimer) settings() Settings {
	if r.Settings == nil {
		return Settings{Enabled: true}
	}
	return r.Settings()
}

// Last is the report of the last run that looked at the disk, nil before any.
func (r *Reclaimer) Last() *Report {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// Run frees space until the free space is above the low watermark plus the
// margin, or until the tiers have nothing more to give. A disk that already
// has that much free gives an empty report and deletes nothing.
func (r *Reclaimer) Run(ctx context.Context, o RunOptions) (Report, error) {
	set := r.settings()
	if !set.Enabled {
		return Report{}, ErrDisabled
	}
	if !r.mu.TryLock() {
		return Report{}, ErrBusy
	}
	defer r.mu.Unlock()

	rep := Report{At: r.now(), Manual: o.Manual, DryRun: set.DryRun}
	if o.Manual {
		rep.DryRun = o.DryRun
	}
	rep.Tiers, rep.Items = []TierSummary{}, []Item{}
	if r.Disk == nil {
		return rep, nil
	}
	d, ok := r.Disk()
	if !ok {
		return rep, nil
	}
	rep.FreeBefore, rep.FreeAfter, rep.Low = d.Free, d.Free, d.Low
	rep.Target = d.Low + Margin(d.Low)
	if d.Free >= d.Low {
		// Nothing to do above the watermark. The margin only decides when to
		// stop once a run has started.
		rep.Met = true
		return rep, nil
	}

	free := d.Free
	for _, tier := range Tiers {
		src := r.source(tier)
		if src == nil {
			continue
		}
		sum := TierSummary{Tier: tier}
		if free >= rep.Target {
			break
		}
		cands, err := src.Candidates(ctx)
		if err != nil {
			sum.Error = err.Error()
			xlog.Warn("disk reclaim: could not list a tier", "tier", tier, "error", err)
			rep.Tiers = append(rep.Tiers, sum)
			continue
		}
		for _, c := range cands {
			if free >= rep.Target || ctx.Err() != nil {
				break
			}
			c.Tier = tier
			it := Item{Candidate: c}
			if rep.DryRun {
				xlog.Info("disk reclaim: would delete", "tier", tier, "item", c.ID, "bytes", c.Size, "reason", c.Reason)
			} else {
				err := src.Delete(ctx, c)
				switch {
				case errors.Is(err, ErrSkipped):
					xlog.Info("disk reclaim: left alone, in use", "tier", tier, "item", c.ID)
					continue
				case err != nil:
					it.Error = err.Error()
					xlog.Warn("disk reclaim: could not delete", "tier", tier, "item", c.ID, "error", err)
					rep.Items = append(rep.Items, it)
					continue
				}
				it.Deleted = true
				xlog.Info("disk reclaim: deleted", "tier", tier, "item", c.ID, "bytes", c.Size, "reason", c.Reason)
			}
			rep.Items = append(rep.Items, it)
			sum.Files++
			sum.Bytes += c.Size
			free += uint64(max(c.Size, 0))
		}
		rep.Tiers = append(rep.Tiers, sum)
		if !rep.DryRun && r.Disk != nil {
			// The disk knows best what it has free now.
			if d2, ok := r.Disk(); ok {
				free = d2.Free
			}
		}
	}
	rep.FreeAfter = free
	for _, t := range rep.Tiers {
		rep.Freed += t.Bytes
	}
	rep.Met = free >= rep.Target
	r.last = &rep
	if r.OnRun != nil {
		r.OnRun(rep)
	}
	return rep, nil
}

func (r *Reclaimer) source(t Tier) Source {
	r.srcMu.RLock()
	defer r.srcMu.RUnlock()
	for _, s := range r.Sources {
		if s.Tier() == t {
			return s
		}
	}
	return nil
}
