// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Most installations publish a finished download by renaming a top-level
// file or directory. Watch that boundary only, keeping the scheduled scan
// for nested edits, lost events and filesystems without notifications.
type assetTree struct{ *Tree }

func (t *assetTree) Subscribe(ctx context.Context, changed func()) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer func() { _ = watcher.Close() }()
	if err = watcher.Add(t.Roots[0].Dir); err != nil {
		return err
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-watcher.Errors:
			return err
		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename|fsnotify.Remove) != 0 {
				timer.Reset(2 * time.Second)
			}
		case <-timer.C:
			changed()
		}
	}
}
