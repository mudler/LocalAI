// SPDX-License-Identifier: MIT
package brandlayer

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// MaxBody bounds one layer on the wire and on disk: three images in base64
// and the text.
const MaxBody = maxFile

// ErrNotServed means the owner does not serve the branding route, because it
// is older or has no layer manager. The Remote then waits long before it asks
// again.
var ErrNotServed = errors.New("the owner does not serve the branding layer")

// Wire is the answer of the owner's branding route. Unchanged stands alone.
// Version is that of the whole view (ViewVersion), not of one asset.
type Wire struct {
	Unchanged bool   `json:"unchanged,omitempty"`
	Version   string `json:"version,omitempty"`
	Present   *bool  `json:"present,omitempty"`
	Layer     *Layer `json:"layer,omitempty"`
}

// Fetch asks the owner for the branding, giving the version the caller
// holds, and returns the raw answer. It returns ErrNotServed when the owner
// does not serve the route and any other error for a failed ask.
type Fetch func(ctx context.Context, known string) ([]byte, error)

// Intervals of the loop. Variables, so tests can shorten them.
var (
	// remoteFirstRetry is how often a frontend asks until the owner answered.
	remoteFirstRetry = 5 * time.Second
	// remoteInterval is how often it asks after that. A change on the owner
	// shows on a frontend within this time, plus the time of one ask.
	remoteInterval = 15 * time.Second
	// remoteBackoff is the wait after an owner that does not serve the route.
	remoteBackoff = 5 * time.Minute
	// remoteTimeout limits one ask.
	remoteTimeout = 10 * time.Second
)

// Remote follows the branding layer of the owner from a frontend. It keeps
// the layer in memory only: a frontend writes no branding file, and shows no
// layer until the owner has answered once. A failed answer of any kind keeps
// the last good layer.
type Remote struct {
	fetch Fetch

	mu       sync.Mutex
	view     View
	has      bool
	version  string // the owner's version of what is held
	loaded   bool
	failing  bool
	failures int
}

// NewRemote makes a Remote that asks the owner through fetch.
func NewRemote(fetch Fetch) *Remote { return &Remote{fetch: fetch} }

// BrandingLayer answers the layer in force, if any.
func (r *Remote) BrandingLayer() (View, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.view, r.has
}

func (r *Remote) answered() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loaded
}

// adopt sets what is held, for tests.
func (r *Remote) adopt(v View, version string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.view, r.has, r.version, r.loaded = v, true, version, true
}

// Refresh asks the owner once and applies the answer.
func (r *Remote) Refresh(ctx context.Context) error {
	r.mu.Lock()
	known := ""
	if r.loaded {
		known = r.version
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	raw, err := r.fetch(ctx, known)
	if err == nil {
		err = r.apply(raw, known)
	}
	r.note(err)
	return err
}

var errDamaged = errors.New("the branding answer of the owner is damaged")

// apply checks an answer and takes it. Nothing changes unless all of it is
// good.
func (r *Remote) apply(raw []byte, known string) error {
	if len(raw) > MaxBody {
		return errDamaged
	}
	var w Wire
	if json.Unmarshal(raw, &w) != nil {
		return errDamaged
	}
	if w.Unchanged {
		// "Unchanged" answers a version the caller sent.
		if known == "" {
			return errDamaged
		}
		return nil
	}
	if w.Version == "" || w.Present == nil {
		return errDamaged
	}
	if !*w.Present {
		if w.Version != ViewVersion(View{}) {
			return errDamaged
		}
		r.take(View{}, false, w.Version)
		return nil
	}
	if w.Layer == nil {
		return errDamaged
	}
	l := *w.Layer
	if err := l.Check(); err != nil {
		return err
	}
	v := View{InstanceName: l.Name, InstanceTagline: l.Tagline, AccentLight: l.AccentLight, AccentDark: l.AccentDark}
	if len(l.Assets) > 0 {
		v.Assets = make(map[string]ViewAsset, len(l.Assets))
		for kind, a := range l.Assets {
			if err := CheckAsset(kind, a.MediaType, a.Data); err != nil {
				return err
			}
			v.Assets[kind] = ViewAsset{ContentType: a.MediaType, Version: AssetVersion(a.Data), Data: a.Data}
		}
	}
	// A body that was damaged on the way gives another version than the
	// owner computed from the original.
	if ViewVersion(v) != w.Version {
		return errDamaged
	}
	r.take(v, true, w.Version)
	return nil
}

func (r *Remote) take(v View, has bool, version string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.view, r.has, r.version, r.loaded = v, has, version, true
}

// note logs the first failure of a run at warn and the rest at debug.
func (r *Remote) note(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		if r.failing {
			xlog.Info("the branding layer of the owner can be read again")
		}
		r.failing, r.failures = false, 0
		return
	}
	r.failures++
	if !r.failing {
		r.failing = true
		xlog.Warn("the branding layer of the owner cannot be read; the last one stays", "error", err)
		return
	}
	xlog.Debug("the branding layer of the owner cannot be read", "error", err, "failures", r.failures)
}

// Run keeps the layer in line with the owner until ctx ends: at once, then
// every remoteFirstRetry until the owner answered once, then every
// remoteInterval. An owner that does not serve the route is asked again after
// remoteBackoff.
func (r *Remote) Run(ctx context.Context) {
	for {
		err := r.Refresh(ctx)
		wait := remoteInterval
		switch {
		case errors.Is(err, ErrNotServed):
			wait = remoteBackoff
		case !r.answered():
			wait = min(wait, remoteFirstRetry)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
