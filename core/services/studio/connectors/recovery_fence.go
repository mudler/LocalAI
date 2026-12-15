// SPDX-License-Identifier: MIT
package connectors

import (
	"context"
	"errors"
	"slices"
	"sync"
)

var ErrRecoveryHeld = errors.New("connector recovery in progress")

// The write side waits for earlier mutations to finish before looking up
// binding IDs. New writes may continue on unrelated add-ons. This barrier
// covers one process only. Distributed recovery must decline connectors.
type bindingFence struct {
	mu       sync.RWMutex
	addons   []string
	bindings map[string]bool
}

func (f *bindingFence) hold(ctx context.Context, ids []string, store Store) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bindings != nil {
		return ErrRecoveryHeld
	}
	all, err := store.AllBindings(ctx)
	if err != nil {
		return err
	}
	f.addons = slices.Clone(ids)
	f.bindings = make(map[string]bool)
	for _, b := range all {
		if slices.Contains(ids, b.AddonID) {
			f.bindings[b.ID] = true
		}
	}
	return nil
}

func (f *bindingFence) ReleaseBindingWrites() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addons = nil
	f.bindings = nil
}

func (f *bindingFence) beginWrite(id, addon string) bool {
	f.mu.RLock()
	if f.bindings[id] || slices.Contains(f.addons, addon) {
		f.mu.RUnlock()
		return false
	}
	return true
}
func (f *bindingFence) endWrite() { f.mu.RUnlock() }

func (s *jsonStore) HoldBindingWrites(ctx context.Context, ids []string) error {
	return s.hold(ctx, ids, s)
}
func (s *gormStore) HoldBindingWrites(ctx context.Context, ids []string) error {
	return s.hold(ctx, ids, s)
}
