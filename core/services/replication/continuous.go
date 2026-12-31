// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/mudler/xlog"
)

type treeSource interface{ roots() []Root }

// A writer can preserve the original size and timestamp, even when it
// changes an existing file in place. Invalidate exactly the notified paths.
// Bound memory during a long transfer by falling back to a fresh scan.
type changedPaths map[string]bool

func (paths changedPaths) add(name string) {
	if len(paths) >= 4096 {
		clear(paths)
		paths[""] = true
	} else if !paths[""] {
		paths[name] = true
	}
}

// Files have a change feed. Object listings, native standby positions and
// providers without subscriptions need a short polling fallback.
func scanInterval(p Policy, provider Provider) time.Duration {
	d := time.Duration(p.IntervalSeconds) * time.Second
	if p.Continuous {
		_, local := provider.(treeSource)
		_, callback := provider.(ChangeSource)
		_, objects := provider.(*objectTree)
		if objects || p.Mode == External || (!local && !callback) {
			d = min(d, 5*time.Second)
		}
	}
	return d
}

// A missed notification only delays publication. Keep the scheduled scan,
// and fall back to polling while a mount is absent, notifications overflow
// or the OS refuses another directory watch.
func watchChanges(ctx context.Context, roots []Root, changed func(changedPaths)) {
	for {
		err := watchOnce(ctx, roots, changed)
		if ctx.Err() != nil {
			return
		}
		xlog.Debug("using replication polling until directory watches recover", "reason", errorSummary(err))
		changed(nil)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func watchOnce(ctx context.Context, roots []Root, changed func(changedPaths)) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	add := func(root Root, dir string) error {
		return filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !entry.IsDir() {
				if name == dir {
					return ErrInvalid
				}
				return nil
			}
			rel, err := filepath.Rel(root.Dir, name)
			if err != nil {
				return err
			}
			if rel != "." && !root.include(filepath.ToSlash(rel), true) {
				return fs.SkipDir
			}
			return w.Add(name)
		})
	}
	for _, root := range roots {
		if err := add(root, root.Dir); err != nil {
			return err
		}
	}

	// Cover writes during subscription setup. Arm once on the first change,
	// never reset on every write: a busy log or WAL must not starve capture.
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	armed := true
	paths := make(changedPaths)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err, ok := <-w.Errors:
			if !ok {
				return fsnotify.ErrClosed
			}
			return err
		case <-timer.C:
			armed = false
			changed(paths)
			clear(paths)
		case event, ok := <-w.Events:
			if !ok {
				return fsnotify.ErrClosed
			}
			if !event.Has(fsnotify.Create | fsnotify.Write | fsnotify.Rename | fsnotify.Remove | fsnotify.Chmod) {
				continue
			}
			for _, root := range roots {
				rel, err := filepath.Rel(root.Dir, event.Name)
				if err != nil || !filepath.IsLocal(rel) {
					continue
				}
				if rel == "." && event.Has(fsnotify.Rename|fsnotify.Remove) {
					return fs.ErrNotExist
				}
				rel = filepath.ToSlash(rel)
				if !root.include(rel, true) {
					continue
				}
				if db, ok := strings.CutSuffix(rel, "-shm"); ok && (slices.Contains(root.CoreDB, db) || root.probe(db)) {
					continue
				}
				paths.add(path.Join(root.Prefix, rel))
				if event.Has(fsnotify.Create) {
					st, err := os.Lstat(event.Name)
					if err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
					if err == nil && st.IsDir() {
						if err := add(root, event.Name); err != nil {
							return err
						}
					}
				}
				if !armed {
					timer.Reset(time.Second)
					armed = true
				}
			}
		}
	}
}
