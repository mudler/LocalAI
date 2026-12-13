// SPDX-License-Identifier: MIT

package sharedbase

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Mode is how a sandbox got its files. It is decided when the sandbox is made
// and stays for its life.
type Mode string

const (
	// ModeShared is a sandbox on a shared base.
	ModeShared Mode = "shared"
	// ModeCopy is a sandbox with a copy of all its files.
	ModeCopy Mode = "copy"
)

// A delta above these is replaced by a new base: what a sandbox holds of its
// own should stay a small part of the files.
const (
	MaxDeltaPaths       = 1000
	minMaxDeltaBytes    = 32 << 20
	maxDeltaBaseQuarter = 4
)

// TooLarge reports whether a delta of that many paths and bytes over a base of
// baseBytes calls for a new base.
func TooLarge(paths int, bytes, baseBytes int64) bool {
	return paths > MaxDeltaPaths || bytes > max(minMaxDeltaBytes, baseBytes/maxDeltaBaseQuarter)
}

// Stats counts how the sandboxes of this process got their files, for the
// administrator.
type Stats struct {
	Shared int `json:"shared"`
	Copied int `json:"copied"`
	// Fallback says why the last sandbox that should have shared copied.
	Fallback string `json:"fallback,omitempty"`
}

// Sharing is the administrator's choice and what came of it. A nil Sharing is
// one that is off.
type Sharing struct {
	// Enabled is asked when a sandbox is made.
	Enabled func() bool

	mu sync.Mutex
	st Stats
}

// On reports whether a new sandbox should share.
func (s *Sharing) On() bool { return s != nil && s.Enabled != nil && s.Enabled() }

// Made records the mode of a new sandbox. why is the reason a sandbox copied
// although sharing is on.
func (s *Sharing) Made(mode Mode, why error) {
	if why != nil {
		log.Printf("sharedbase: not sharing, copying all the files: %v", why)
	}
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode == ModeShared {
		s.st.Shared++
		return
	}
	s.st.Copied++
	if why != nil {
		s.st.Fallback = why.Error()
	}
}

// Stats returns the counts.
func (s *Sharing) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

// Layered is the files of a sandbox on a base with a delta above it.
type Layered struct {
	Base  Base
	Delta Delta
}

// Layer fills the empty folder delta for holder: over the base in from when
// from is set, else over the newest base of the view. When the changes since
// that base are too many, it takes a newer base, which it builds when there is
// none. The base it returns is referenced by holder; a base it was given in
// from stays referenced, and the caller releases it once the new one is in use.
func (c *Cache) Layer(ctx context.Context, st workspace.Store, v workspace.View, holder, delta, scratch string, from *Base) (l Layered, err error) {
	if from != nil {
		l.Base = *from
	} else if l.Base, err = c.Acquire(ctx, st, v, holder, -1); err != nil {
		return Layered{}, err
	}
	first := l.Base
	// drop releases what this call acquired and does not return.
	drop := func(b Base) {
		if from == nil || b.Dir != from.Dir {
			c.Release(b.Dir, holder)
		}
	}
	l.Delta, err = BuildDelta(ctx, st, v, l.Base.Rev, l.Base.Tree, delta, scratch)
	rebase := errors.Is(err, sandbox.ErrFullSync) || (err == nil && TooLarge(l.Delta.Paths, l.Delta.Bytes, l.Base.Bytes))
	if err != nil && !rebase {
		drop(first)
		return Layered{}, err
	}
	if !rebase {
		return l, nil
	}
	if err := emptyDir(delta); err != nil {
		drop(first)
		return Layered{}, err
	}
	next, err := c.Acquire(ctx, st, v, holder, first.Rev)
	drop(first)
	if err != nil {
		return Layered{}, err
	}
	l.Base = next
	if l.Delta, err = BuildDelta(ctx, st, v, next.Rev, next.Tree, delta, scratch); err != nil {
		drop(next)
		return Layered{}, fmt.Errorf("sharedbase: the delta over a new base: %w", err)
	}
	return l, nil
}

// emptyDir removes what is in dir and keeps dir.
func emptyDir(dir string) error {
	if err := removeTree(dir); err != nil {
		return err
	}
	return os.Mkdir(dir, 0o755) // #nosec G301 -- read by the sandbox
}
