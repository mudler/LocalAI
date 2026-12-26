package promptcache

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// Free-space watermarks. The backend applies the same constants before it
// writes (prompt_cache_policy.h), so both sides agree on when the disk is too
// full for the cache.
//
// A pure percentage of the disk is wrong on a large disk: 15% of 2 TB is
// 300 GB, and a node with 200 GB free would stop caching for no reason. The
// low watermark is a percentage of the disk clamped between an absolute floor
// and an absolute ceiling, so a node that has more than the ceiling free
// always keeps the cache on.
const (
	// LowWatermarkPercent is the share of the disk the low watermark asks
	// for, before the floor and the ceiling apply.
	LowWatermarkPercent = 15
	// LowWatermarkMinBytes is the floor of the low watermark.
	LowWatermarkMinBytes = uint64(10) << 30
	// LowWatermarkMaxBytes is the ceiling of the low watermark: a disk with
	// more than this free is never paused by the default rule.
	LowWatermarkMaxBytes = uint64(50) << 30
	// CriticalWatermarkPercent and CriticalWatermarkMaxBytes make the
	// critical watermark: 5% of the disk, at most 10 GiB. The percentage
	// only matters on a small disk.
	CriticalWatermarkPercent  = 5
	CriticalWatermarkMaxBytes = uint64(10) << 30
)

// LowWatermark is the free space under which the cache pauses:
// clamp(15% of the disk, 10 GiB, 50 GiB). A disk of 40 GiB or less asks for
// 10 GiB, a disk of 1.9 TB asks for 50 GiB.
func LowWatermark(total uint64) uint64 {
	return min(max(total/100*LowWatermarkPercent, LowWatermarkMinBytes), LowWatermarkMaxBytes)
}

// CriticalWatermark is the free space under which the cache is disabled:
// 5% of the disk, at most 10 GiB.
func CriticalWatermark(total uint64) uint64 {
	return min(total/100*CriticalWatermarkPercent, CriticalWatermarkMaxBytes)
}

// Watermarks are the low and critical watermarks of a filesystem of total
// bytes: lowOverride and criticalOverride when not 0, else the default rule.
// The critical watermark is clamped to the low one.
func Watermarks(total, lowOverride, criticalOverride uint64) (low, critical uint64) {
	low, critical = LowWatermark(total), CriticalWatermark(total)
	if lowOverride > 0 {
		low = lowOverride
	}
	if criticalOverride > 0 {
		critical = criticalOverride
	}
	return low, min(critical, low)
}

// FSStats are the numbers of one filesystem.
type FSStats struct {
	Free   uint64 // bytes an unprivileged process may still write
	Total  uint64
	Device uint64 // id of the filesystem; two paths with the same id share it
	// FSType names the type of the filesystem when the platform tells it,
	// else it is empty.
	FSType string
	// Network is true when the filesystem is a network or FUSE filesystem
	// (NFS, SMB, sshfs, s3fs, Ceph...). The disk tier is off on such a
	// root: its files would cross the network on every load, and the
	// locking and rename rules the cache needs may not hold. False when the
	// type is local or unknown.
	Network bool
}

// StatProvider reads the filesystem of a path. Tests use a fake.
type StatProvider interface {
	Stat(path string) (FSStats, error)
}

// State is the state of the disk tier on this node.
type State string

const (
	// StateOn: the disk has room and the cache works.
	StateOn State = "on"
	// StatePaused: the free space is under the low watermark. Nothing new
	// is written and the oldest files go until the free space is back.
	StatePaused State = "paused_low_disk"
	// StateDisabled: the free space is under the critical watermark. The
	// cache stays off until the free space is above the low watermark.
	StateDisabled State = "disabled_disk_full"
	// StateUnknown: the filesystem could not be read.
	StateUnknown State = "unknown"
)

// nextState applies the watermarks with hysteresis: a disabled cache comes
// back only above the low watermark, not when it leaves the critical zone.
func nextState(prev State, free, low, critical uint64) State {
	switch {
	case free < critical:
		return StateDisabled
	case prev == StateDisabled && free < low:
		return StateDisabled
	case free < low:
		return StatePaused
	}
	return StateOn
}

// Status is what the last sweep saw.
type Status struct {
	State State `json:"state"`
	// CacheBytes is what the cache holds after the sweep.
	CacheBytes int64 `json:"cache_bytes"`
	// FreeBytes and TotalBytes are the numbers of the filesystem that holds
	// the cache (the models filesystem when they share it).
	FreeBytes  uint64 `json:"free_bytes"`
	TotalBytes uint64 `json:"total_bytes"`
	// LowWatermarkBytes and CriticalWatermarkBytes are the thresholds of
	// that filesystem.
	LowWatermarkBytes      uint64 `json:"low_watermark_bytes"`
	CriticalWatermarkBytes uint64 `json:"critical_watermark_bytes"`
	// MaxBytes is the configured cap, EffectiveCapBytes the cap the sweep
	// enforced: never more than the cache plus the free space over the low
	// watermark, so the cache never fills the disk.
	MaxBytes          int64 `json:"max_bytes"`
	EffectiveCapBytes int64 `json:"effective_cap_bytes"`
	// SharesModelsDisk is true when the models are on the same filesystem.
	SharesModelsDisk bool `json:"shares_models_disk"`
	// Removed is what the sweep deleted.
	Removed Result `json:"removed"`
	// Since is the time, in Unix seconds, of the last change of State seen
	// by this process, or 0 when the state has not changed since start (a
	// node that starts paused reports its start). Alerts key on it.
	Since int64 `json:"since,omitempty"`
	// PreviousBadSeconds is, after a return to StateOn, how long the cache
	// stayed paused or disabled. 0 in any other state.
	PreviousBadSeconds int64 `json:"previous_bad_seconds,omitempty"`
	// Reclaimed is what the last reclaim run freed before this sweep.
	Reclaimed *Reclaimed `json:"reclaimed,omitempty"`
}

// Reclaimed is the outcome of the last run of the reclaimer of a node, as the
// status shows it.
type Reclaimed struct {
	// At is the time of the run, in Unix seconds.
	At int64 `json:"at"`
	// Files and Bytes are what the run deleted.
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// DryRun is true when nothing was deleted.
	DryRun bool `json:"dry_run,omitempty"`
	// Failed counts the files and tiers the run could not delete or list.
	Failed int `json:"failed,omitempty"`
	// Short is true when the disk was still under the low mark after the run.
	Short bool `json:"short,omitempty"`
}

// ShortBytes is how much must be freed for a paused or disabled cache to work
// again: both come back when the free space reaches the low mark (nextState).
// 0 in any other state, and when the free space is already there and the next
// sweep will see it.
func (s Status) ShortBytes() uint64 {
	if (s.State != StatePaused && s.State != StateDisabled) || s.FreeBytes >= s.LowWatermarkBytes {
		return 0
	}
	return s.LowWatermarkBytes - s.FreeBytes
}

// Janitor sweeps one root and remembers the disk state between sweeps, for
// the hysteresis and to log a transition once.
type Janitor struct {
	// Store holds the files; NewDiskStore(Root) when nil.
	Store Store
	// Root is the directory of the store on this node, for the numbers of
	// its filesystem.
	Root string
	// ModelsPath is the models directory of the node. When it is on the
	// same filesystem as Root, its numbers decide: the cache must never
	// compete with model downloads.
	ModelsPath string
	Stats      StatProvider

	// Now is the clock; time.Now when nil.
	Now func() time.Time

	mu        sync.Mutex
	last      Status
	since     int64
	badSince  int64
	prevBad   int64
	reclaimed *Reclaimed
}

func (j *Janitor) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

// NoteReclaim records the outcome of a reclaim run for the status. A run that
// finds nothing more, after a run that deleted files and was not enough, keeps
// the count of those files: the sweep repeats every few minutes, and the
// status must not forget what was already tried.
func (j *Janitor) NoteReclaim(r Reclaimed) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if p := j.reclaimed; p != nil && p.Short && !p.DryRun && !r.DryRun && r.Files == 0 {
		r.Files, r.Bytes = p.Files, p.Bytes
	}
	j.reclaimed = &r
	j.last.Reclaimed = &r
}

// ExistingDir is path or its nearest parent that exists, so a root that the
// backend did not create yet still has a filesystem.
func ExistingDir(path string) string {
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return p
		}
		if filepath.Dir(p) == p {
			return p
		}
	}
}

func (j *Janitor) store() Store {
	if j.Store != nil {
		return j.Store
	}
	return NewDiskStore(j.Root)
}

// readDisk reads the filesystem that decides: the one of the models when it is
// the one of the cache, else the one of the cache. ok is false when it cannot
// be read.
func (j *Janitor) readDisk() (st FSStats, ok, sharesModels bool) {
	if j.Stats == nil {
		return FSStats{}, false, false
	}
	s, err := j.Stats.Stat(ExistingDir(j.Root))
	if err != nil {
		return FSStats{}, false, false
	}
	if j.ModelsPath != "" {
		if m, err := j.Stats.Stat(ExistingDir(j.ModelsPath)); err == nil && m.Device == s.Device {
			return m, true, true
		}
	}
	return s, true, false
}

// DiskNumbers gives the free space and the watermarks of the filesystem that
// decides the state of the cache, with the overrides of p. ok is false when
// the filesystem cannot be read.
func (j *Janitor) DiskNumbers(p Policy) (free, total, low, critical uint64, ok bool) {
	st, ok, _ := j.readDisk()
	if !ok {
		return 0, 0, 0, 0, false
	}
	low, critical = Watermarks(st.Total, p.LowFreeBytes, p.CriticalFreeBytes)
	return st.Free, st.Total, low, critical, true
}

// Sweep enforces p, with p.MaxBytes as the configured cap (0 for none), and
// the free-space watermarks of the filesystem on top.
func (j *Janitor) Sweep(ctx context.Context, p Policy) (Status, error) {
	s := j.store()
	entries, err := s.List(ctx, "")
	if err != nil {
		return j.Last(), err
	}

	st := Status{State: StateUnknown, MaxBytes: p.MaxBytes}
	fsStats, haveStats, shares := j.readDisk()
	st.SharesModelsDisk = shares

	j.mu.Lock()
	prev := j.last.State
	j.mu.Unlock()

	if haveStats {
		low, critical := Watermarks(fsStats.Total, p.LowFreeBytes, p.CriticalFreeBytes)
		st.FreeBytes, st.TotalBytes = fsStats.Free, fsStats.Total
		st.LowWatermarkBytes, st.CriticalWatermarkBytes = low, critical
		st.State = nextState(prev, fsStats.Free, low, critical)
	}

	st.Removed = sweepEntries(ctx, s, entries, p, func(live, removed int64) int64 {
		capBytes := int64(-1)
		if p.MaxBytes > 0 {
			capBytes = p.MaxBytes
		}
		if haveStats {
			// The cache may grow only into the free space over the low
			// watermark; under it, it shrinks by what is missing.
			// The free space was read before the sweep: add what the
			// time to live and the quotas freed since.
			room := live + int64(fsStats.Free) + removed - int64(st.LowWatermarkBytes)
			room = max(room, 0)
			if capBytes < 0 || room < capBytes {
				capBytes = room
			}
		}
		st.EffectiveCapBytes = max(capBytes, 0)
		return capBytes
	})

	if haveStats {
		// What the sweep deleted is free now.
		st.FreeBytes += uint64(st.Removed.Bytes)
	}
	if u, err := s.Stat(ctx); err == nil {
		st.CacheBytes = u.Bytes
	}

	if st.State != prev {
		j.noteChange(st.State)
		switch st.State {
		case StateDisabled:
			xlog.Warn("prompt cache disk tier disabled: the disk is almost full",
				"root", j.Root, "free_bytes", st.FreeBytes, "critical_bytes", st.CriticalWatermarkBytes)
		case StatePaused:
			xlog.Info("prompt cache disk tier paused: low disk space",
				"root", j.Root, "free_bytes", st.FreeBytes, "low_bytes", st.LowWatermarkBytes)
		case StateOn:
			if prev != "" && prev != StateUnknown {
				xlog.Info("prompt cache disk tier back on", "root", j.Root, "free_bytes", st.FreeBytes)
			}
		}
	}

	j.mu.Lock()
	st.Since, st.Reclaimed = j.since, j.reclaimed
	if st.State == StateOn {
		st.PreviousBadSeconds = j.prevBad
		// The disk recovered: the next low period starts with a clean count.
		if st.Reclaimed != nil && st.Reclaimed.Short {
			r := *st.Reclaimed
			r.Short = false
			j.reclaimed, st.Reclaimed = &r, &r
		}
	}
	j.last = st
	j.mu.Unlock()
	return st, nil
}

// noteChange keeps the time of a change of state and how long a bad period
// lasted. A change to or from unknown is not a change of the disk, so it sets
// nothing; a first reading of a bad state counts.
func (j *Janitor) noteChange(next State) {
	now := j.now().Unix()
	j.mu.Lock()
	defer j.mu.Unlock()
	bad := func(s State) bool { return s == StatePaused || s == StateDisabled }
	switch {
	case bad(next) && j.badSince == 0:
		j.badSince, j.prevBad = now, 0
		j.since = now
	case bad(next):
		j.since = now // paused to disabled, or back
	case next == StateOn && j.badSince != 0:
		j.prevBad = now - j.badSince
		j.badSince = 0
		j.since = now
	}
}

// Last is the status of the last sweep.
func (j *Janitor) Last() Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.last
}

// NodeUsage is what one node reports about its disk tier: the files it holds
// and the state of its disk at the last sweep. A node sends it as is.
type NodeUsage struct {
	Usage
	Status Status `json:"status"`
}

// Usage reports what the root holds now, with the status of the last sweep.
func (j *Janitor) Usage(ctx context.Context) (NodeUsage, error) {
	u, err := j.store().Stat(ctx)
	return NodeUsage{Usage: u, Status: j.Last()}, err
}
