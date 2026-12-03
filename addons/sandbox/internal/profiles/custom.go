// SPDX-License-Identifier: MIT
package profiles

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox/ociimage"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The profiles an administrator added are not in the release. The host sends
// the definition of the one a call uses, and the record keeps it, so that the
// status can report it and its image can be deleted later.

// customReason is what the model and the person read about a custom profile
// that cannot be had. The real error names the image, which only an
// administrator may see.
const customReason = "its image could not be prepared; an administrator can see why in the Sandbox settings"

var (
	errNoProfile   = errors.New("no such profile")
	errNoBaseImage = errors.New("this release has no base image")
)

// Sync takes in what the host says about the custom profiles: it remembers the
// selected definition, drops those that no longer exist and deletes the images
// nothing needs. A nil set says nothing, so nothing is deleted.
func (d *Delivery) Sync(ctx context.Context, set *contract.CustomProfiles) {
	if set == nil {
		return
	}
	d.mu.Lock()
	if s := set.Selected; s != nil {
		if _, ok := d.declared(s.ID); !ok {
			def := *s
			def.Tools = slices.Clone(s.Tools)
			r := d.rec[s.ID]
			r.Custom = &def
			// A new image or a new base: the old composite never runs again.
			if r.Current != "" && r.Current != d.currentLocked(s.ID, r) {
				r.pend(r.Current)
				r.Current = ""
			}
			d.rec[s.ID] = r
		}
	}
	for id, r := range d.rec {
		if r.Custom == nil || slices.Contains(set.Live, id) {
			continue
		}
		r.pend(r.Current)
		r.Current, r.Custom = "", nil
		d.rec[id] = r
	}
	d.mu.Unlock()
	// Without a cache the old references stay pending until there is one.
	cache, err := d.o.Cache()
	if err != nil {
		cache = nil
	}
	d.sweep(ctx, cache)
}

// Retry forgets a failed pull of the image of id, so the next use tries again
// without waiting for the backoff.
func (d *Delivery) Retry(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ref := d.currentLocked(id, d.rec[id])
	if pl, ok := d.pulls[ref]; ok && isDone(pl) && pl.err != nil {
		delete(d.pulls, ref)
	}
}

// Known returns the profiles of this release, then the custom ones by ID.
func (d *Delivery) Known() []contract.ExecutionProfile {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.knownLocked()
}

func (d *Delivery) knownLocked() []contract.ExecutionProfile {
	out := slices.Clone(d.o.Declared)
	for _, id := range slices.Sorted(maps.Keys(d.rec)) {
		if _, ok := d.declared(id); ok {
			continue
		}
		if def := d.rec[id].Custom; def != nil {
			out = append(out, customProfile(*def))
		}
	}
	return out
}

func customProfile(def contract.ImageProfile) contract.ExecutionProfile {
	tools := make([]contract.ProfileTool, len(def.Tools))
	for i, name := range def.Tools {
		tools[i].Name = name
	}
	return contract.ExecutionProfile{ID: def.ID, Title: def.Title,
		CPUs: def.CPUs, MemoryMiB: def.MemoryMiB, DiskMiB: def.DiskMiB, Tools: tools}
}

// Current is the image reference a profile runs now: the one of this release,
// or for a custom profile its image under the release's base image. It is ""
// when there is none.
func (d *Delivery) Current(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.currentLocked(id, d.rec[id])
}

func (d *Delivery) currentLocked(id string, r record) string {
	if _, ok := d.declared(id); ok {
		return d.o.Images[id]
	}
	base := d.o.Images[Base]
	if r.Custom == nil || base == "" {
		return ""
	}
	return ociimage.OverlayRef(base, r.Custom.Image)
}

// pend marks ref to be deleted once nothing needs it.
func (r *record) pend(ref string) {
	if ref != "" && !slices.Contains(r.Pending, ref) {
		r.Pending = append(r.Pending, ref)
	}
}

// sweep deletes the pending references that nothing needs, and saves the
// record. With neither ForgetOld nor a cache, nothing can delete them.
func (d *Delivery) sweep(ctx context.Context, cache sandbox.ImageCache) {
	d.mu.Lock()
	inUse := map[string]bool{}
	if d.o.InUse != nil {
		inUse = d.o.InUse()
	}
	// held references are recorded as the image of a profile. wanted ones are
	// what a custom definition runs, also before its first use: two profiles
	// may share an image.
	held, wanted := map[string]bool{}, map[string]bool{}
	for id, r := range d.rec {
		held[r.Current], held[r.Previous] = true, true
		if r.Custom != nil {
			wanted[d.currentLocked(id, r)] = true
		}
	}
	canForget := d.o.ForgetOld != nil || cache != nil
	var drop []string
	for id, r := range d.rec {
		var keep []string
		for _, old := range r.Pending {
			pl := d.pulls[old]
			switch {
			case held[old]: // its holder marks it again when it lets go
			case !canForget || wanted[old] || inUse[old] || (pl != nil && !isDone(pl)):
				keep = append(keep, old)
			case !slices.Contains(drop, old):
				drop = append(drop, old)
			}
		}
		r.Pending = keep
		d.rec[id] = r
		if r.Custom == nil && r.Current == "" && r.Previous == "" && len(r.Pending) == 0 {
			delete(d.rec, id)
		}
	}
	d.saveLocked()
	d.mu.Unlock()
	for _, old := range drop {
		if d.o.ForgetOld != nil {
			d.o.ForgetOld(ctx, old)
		} else if err := cache.ForgetImage(ctx, old); err != nil {
			xlog.Warn("sandbox: cannot delete an old image", "image", old, "error", err)
		}
	}
}
