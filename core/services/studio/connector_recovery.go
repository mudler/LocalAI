// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

type bindingPoll struct {
	addon  string
	cancel context.CancelFunc
	done   chan struct{}
}

// HoldBindings stops selected polls before the runtime is quiesced. Save
// the registered kinds while available so validation still works offline.
func (c *Connectors) HoldBindings(ctx context.Context, ids []string) error {
	kinds, err := c.o.Transport.Kinds(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if len(c.held) != 0 {
		c.mu.Unlock()
		return errors.New("connectors: recovery in progress")
	}
	c.held = slices.Clone(ids)
	c.heldKinds = kinds
	var waits []<-chan struct{}
	for _, loop := range c.loops {
		if slices.Contains(ids, loop.addon) {
			loop.cancel()
			waits = append(waits, loop.done)
		}
	}
	c.mu.Unlock()
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			c.ReleaseBindings()
			return ctx.Err()
		}
	}
	bindings, err := c.o.Store.AllBindings(ctx)
	if err != nil {
		c.ReleaseBindings()
		return err
	}
	selected := map[string]bool{}
	for _, b := range bindings {
		if slices.Contains(ids, b.AddonID) {
			selected[b.ID] = true
		}
	}
	for {
		busy := false
		c.smu.Lock()
		for key, st := range c.senders {
			binding, _, _ := strings.Cut(key, "\x00")
			if selected[binding] && (st.active || st.joining > 0) {
				busy = true
				break
			}
		}
		c.smu.Unlock()
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			c.ReleaseBindings()
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (c *Connectors) ReleaseBindings() {
	c.mu.Lock()
	c.held = nil
	c.heldKinds = nil
	c.mu.Unlock()
	c.Notify()
}

func (c *Connectors) RecoveryKinds(ctx context.Context) ([]ConnectorKind, error) {
	c.mu.Lock()
	kinds, held := c.heldKinds, len(c.held) > 0
	c.mu.Unlock()
	if held {
		return kinds, nil
	}
	return c.o.Transport.Kinds(ctx)
}

// PublishBindings serializes the final duplicate check with local edits.
func (c *Connectors) PublishBindings(ctx context.Context, id string, check func() error) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := check(); err != nil {
		return err
	}
	if err := c.o.Store.PublishRestore(ctx, id); err != nil {
		return err
	}
	c.Notify()
	return nil
}
