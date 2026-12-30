package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/mudler/xlog"

	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// settle collects the events of a burst into one scan.
const settle = 200 * time.Millisecond

// scanLoop scans at start, each scanInterval, and when the watcher saw a
// change. While the cluster copy is off it only looks at the settings.
func (a *Agent) scanLoop(ctx context.Context) {
	var w *watcher
	defer func() { w.close() }()
	for ctx.Err() == nil {
		if a.cluster() == nil {
			w.close()
			w = nil
			a.reset()
			pause(ctx, nil, settingsPoll)
			continue
		}
		if w == nil {
			w = newWatcher(a.wakeScan)
		}
		// Watch before the scan, so a file between the two is not missed.
		w.watch(a.root)
		if err := a.scan(ctx); err != nil && ctx.Err() == nil {
			xlog.Warn("prompt cache cluster copy: cannot read the cache directory", "root", a.root, "error", err)
		}
		a.sendUses(ctx)
		next := time.Now().Add(scanInterval)
		for ctx.Err() == nil && a.cluster() != nil && time.Now().Before(next) {
			select {
			case <-ctx.Done():
			case <-a.wakeScan:
				pause(ctx, nil, settle)
				next = time.Time{}
			case <-time.After(min(settingsPoll, time.Until(next))):
			}
		}
	}
}

// reset forgets the queue when the cluster copy goes off: the store may be
// empty when it comes back.
func (a *Agent) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.waiting)
	clear(a.done)
	clear(a.optedOut)
	clear(a.pulled)
	a.lastUse, a.usesAt, a.usesOK = nil, time.Time{}, time.Time{}
	a.backoff, a.retryAt, a.pendingAt = 0, time.Time{}, -1
}

// watcher wakes the scan when a cache file appears or is used. The scan is the
// source of truth, so a watcher that fails only makes an upload later.
type watcher struct{ fs *fsnotify.Watcher }

func newWatcher(wakeScan chan struct{}) *watcher {
	fs, err := fsnotify.NewWatcher()
	if err != nil {
		xlog.Debug("prompt cache cluster copy: no file events, scanning only", "error", err)
		return &watcher{}
	}
	go func() {
		for fs.Events != nil || fs.Errors != nil {
			select {
			case ev, ok := <-fs.Events:
				if !ok {
					return
				}
				// A new directory, a finished file, or the touch of a use.
				// The writes of a partial file are not of interest.
				name := filepath.Base(ev.Name)
				if ev.Has(fsnotify.Create) && !strings.Contains(name, ".") ||
					ev.Has(fsnotify.Create|fsnotify.Chmod) && filepath.Ext(name) == ".cache" {
					wake(wakeScan)
				}
			case _, ok := <-fs.Errors:
				if !ok {
					return
				}
				wake(wakeScan) // events may be lost
			}
		}
	}()
	return &watcher{fs: fs}
}

func (w *watcher) close() {
	if w != nil && w.fs != nil {
		_ = w.fs.Close()
		w.fs = nil
	}
}

// watch adds the root and the directories under it, down to the model
// directories. Adding one twice is harmless.
func (w *watcher) watch(root string) {
	if w.fs == nil {
		return
	}
	add := func(dir string) []os.DirEntry {
		if w.fs.Add(dir) != nil {
			return nil
		}
		entries, _ := os.ReadDir(dir)
		return slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !e.IsDir() })
	}
	for _, backend := range add(root) {
		for _, model := range add(filepath.Join(root, backend.Name())) {
			_ = w.fs.Add(filepath.Join(root, backend.Name(), model.Name()))
		}
	}
}

// scan reads the cache directory: it queues what the store may not have, and
// sees which pulled files were used.
func (a *Agent) scan(ctx context.Context) error {
	c := a.cluster()
	if c == nil {
		return nil
	}
	a.scanning.Lock()
	defer a.scanning.Unlock()
	start := a.clock.now()
	entries, err := a.store.List(ctx, "")
	if err != nil {
		return err
	}
	entries = slices.DeleteFunc(entries, func(e pc.Entry) bool { return e.Partial })
	slices.SortFunc(entries, newestFirst)
	present := make(map[pc.Key]pc.Entry, len(entries))
	for _, e := range entries {
		present[e.Key] = e
	}
	a.judgePulled(entries, present)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastUse = slices.Clone(entries[:min(len(entries), maxLastUse)])
	for k, d := range a.done {
		// An entry finished after the listing may be missing in it.
		if _, ok := present[k]; !ok && d.at.Before(start) {
			delete(a.done, k)
		}
	}
	for k := range a.optedOut {
		if _, ok := present[k]; !ok {
			delete(a.optedOut, k)
		}
	}
	queue := make(map[pc.Key]*item, min(len(entries), maxWaiting))
	for _, e := range entries {
		if d, ok := a.done[e.Key]; ok && d.size == e.Size &&
			(d.retryAt.IsZero() || start.Before(d.retryAt) && !e.LastUse.After(d.lastUse)) {
			continue
		}
		if slices.Contains(c.OptOut, e.Model16) {
			if !a.optedOut[e.Key] {
				a.optedOut[e.Key] = true
				a.skip(skipOptOut)
			}
			continue
		}
		if len(queue) == maxWaiting {
			break
		}
		it := a.waiting[e.Key]
		if it == nil || it.size != e.Size {
			it = &item{key: e.Key, size: e.Size}
		}
		it.lastUse = e.LastUse
		queue[e.Key] = it
	}
	a.waiting = queue
	if len(queue) > 0 {
		wake(a.wakeUpload)
	}
	return nil
}

// judgePulled counts a pulled file as a hit when the backend used it: it
// touched the file, or replaced it by a longer entry that extends it.
func (a *Agent) judgePulled(entries []pc.Entry, present map[pc.Key]pc.Entry) {
	now := a.clock.now()
	a.mu.Lock()
	open := make(map[pc.Key]pulledEntry, len(a.pulled))
	for k, p := range a.pulled {
		open[k] = p
	}
	a.mu.Unlock()
	for k, p := range open {
		e, there := present[k]
		hit := there && e.LastUse.After(p.mtime)
		if !there {
			hit = slices.ContainsFunc(entries, func(e pc.Entry) bool {
				if !sameGroup(e.Key, k) || !e.LastUse.After(p.mtime) {
					return false
				}
				h, err := a.header(e.Key)
				return err == nil && h.Extends(k, p.nTokens)
			})
		}
		if !hit && there && now.Sub(p.at) < missAfter {
			continue
		}
		a.mu.Lock()
		if hit {
			a.counters.PullHits++
		} else {
			a.counters.PullMisses++
		}
		delete(a.pulled, k)
		a.mu.Unlock()
	}
}
