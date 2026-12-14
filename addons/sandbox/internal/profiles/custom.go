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
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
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

// Sync takes in what the host says about the custom profiles: it drops those
// that no longer exist, remembers the selected definition and deletes the
// images nothing needs. A nil set says nothing, so nothing is deleted.
func (d *Delivery) Sync(ctx context.Context, set *contract.CustomProfiles) {
	if d.apply(set) {
		d.sweepActive(ctx)
	}
}

// SyncLater is Sync for a caller that must not wait: the definitions are taken
// in before it returns, and the images are deleted in the background. The
// sweep claims each entry it deletes, so a later call of that image waits.
func (d *Delivery) SyncLater(ctx context.Context, set *contract.CustomProfiles) {
	if d.apply(set) && d.begin() {
		go func() {
			defer d.bg.Done()
			d.sweepActive(context.WithoutCancel(ctx))
		}()
	}
}

// apply records what the host says about the custom profiles and reports
// whether it said something.
func (d *Delivery) apply(set *contract.CustomProfiles) bool {
	if set == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// Removals come first, so that they make room under the limit.
	for id, r := range d.rec {
		if r.Custom != nil && !slices.Contains(set.Live, id) {
			d.dropLocked(id)
		}
	}
	if s := set.Selected; s != nil && slices.Contains(set.Live, s.ID) {
		d.takeLocked(*s)
	}
	d.saveLocked()
	return true
}

// sweepActive sweeps with the cache of the active backend.
func (d *Delivery) sweepActive(ctx context.Context) {
	// Without a cache the old references stay pending until there is one.
	cache, err := d.o.Cache()
	if err != nil {
		cache = nil
	}
	d.sweep(ctx, cache)
}

// takeLocked records the definition of a custom profile. The host checks it
// already, but its image is pulled and booted here, so it is checked again.
func (d *Delivery) takeLocked(def contract.ImageProfile) {
	if _, ok := d.declared(def.ID); ok || !contract.ValidProfileID(def.ID) {
		return
	}
	if !contract.ValidImageRef(def.Image) {
		// The old definition is not what the host means any more either.
		xlog.Warn("sandbox: refused a custom profile whose image is not name@sha256", "profile", def.ID)
		d.dropLocked(def.ID)
		return
	}
	r := d.rec[def.ID]
	if r.Custom == nil && d.customCountLocked() >= sandboxpolicy.MaxCustomProfiles {
		xlog.Warn("sandbox: refused a custom profile over the limit", "profile", def.ID, "limit", sandboxpolicy.MaxCustomProfiles)
		return
	}
	def.Tools = slices.Clone(def.Tools)
	r.Custom = &def
	// A new image or a new base: the old composite never runs again.
	if r.Current != "" && r.Current != d.currentLocked(def.ID, r) {
		r.pend(r.Current)
		r.Current = ""
	}
	d.rec[def.ID] = r
}

// dropLocked forgets the definition of a custom profile and marks its image to
// be deleted.
func (d *Delivery) dropLocked(id string) {
	r, ok := d.rec[id]
	if !ok || r.Custom == nil {
		return
	}
	r.pend(r.Current)
	r.Current, r.Custom = "", nil
	d.rec[id] = r
}

func (d *Delivery) customCountLocked() (n int) {
	for _, r := range d.rec {
		if r.Custom != nil {
			n++
		}
	}
	return n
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

// cacheKey names the cache entry of ref. The cache is keyed by digest, so two
// repository names with one digest share an entry. It needs no network.
func cacheKey(ref string) string {
	digest, _, err := ociimage.Resolve(context.Background(), ref)
	if err != nil {
		return ref // not a reference the cache can hold under another name
	}
	return digest
}

func cacheKeys(refs map[string]bool) map[string]bool {
	out := map[string]bool{}
	for ref, ok := range refs {
		if ok {
			out[cacheKey(ref)] = true
		}
	}
	return out
}

// sweep deletes the cache entries of the pending references that nothing
// needs, and saves the record. With neither ForgetOld nor a cache, nothing can
// delete them.
func (d *Delivery) sweep(ctx context.Context, cache sandbox.ImageCache) {
	d.mu.Lock()
	inUse := map[string]bool{}
	if d.o.InUse != nil {
		inUse = cacheKeys(d.o.InUse())
	}
	// held entries are recorded as the image of a profile. wanted ones are
	// what a custom definition runs, also before its first use: two profiles
	// may share an image.
	held, wanted, pulling := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for id, r := range d.rec {
		held[r.Current], held[r.Previous] = true, true
		if r.Custom != nil {
			wanted[d.currentLocked(id, r)] = true
		}
	}
	for ref, pl := range d.pulls {
		pulling[ref] = !isDone(pl)
	}
	delete(held, "")
	delete(wanted, "")
	held, wanted, pulling = cacheKeys(held), cacheKeys(wanted), cacheKeys(pulling)
	canForget := d.o.ForgetOld != nil || cache != nil
	drop := map[string]string{} // cache key to the reference to delete
	for id, r := range d.rec {
		// A reference stays pending until its entry is deleted, so that a
		// deletion that fails or is interrupted is tried again.
		var keep []string
		for _, old := range r.Pending {
			key := cacheKey(old)
			switch {
			case held[key]: // its holder marks it again when it lets go
			case drop[key] != "": // the same entry
				keep = append(keep, old)
			case !canForget || wanted[key] || inUse[key] || pulling[key] || d.claims[key] > 0 || d.forgetting[key] != nil:
				keep = append(keep, old)
			default:
				keep = append(keep, old)
				drop[key] = old
				d.forgetting[key] = make(chan struct{})
			}
		}
		r.Pending = keep
		d.putLocked(id, r)
	}
	d.saveLocked()
	d.mu.Unlock()
	// A caller that stops (a cancelled turn) must not stop the deletions half
	// way.
	ctx = context.WithoutCancel(ctx)
	for key, old := range drop {
		var err error
		if d.o.ForgetOld != nil {
			err = d.o.ForgetOld(ctx, old)
		} else {
			err = cache.ForgetImage(ctx, old)
		}
		if err != nil {
			xlog.Warn("sandbox: cannot delete an old image, will try again", "image", old, "error", err)
		}
		d.mu.Lock()
		if err == nil {
			d.forgotLocked(key)
		}
		close(d.forgetting[key])
		delete(d.forgetting, key)
		d.mu.Unlock()
	}
}

// putLocked stores the record of id, or removes it when it says nothing.
func (d *Delivery) putLocked(id string, r record) {
	if r.Custom == nil && r.Current == "" && r.Previous == "" && len(r.Pending) == 0 {
		delete(d.rec, id)
		return
	}
	d.rec[id] = r
}

// forgotLocked takes the references of a deleted cache entry off the pending
// lists and saves the record.
func (d *Delivery) forgotLocked(key string) {
	for id, r := range d.rec {
		r.Pending = slices.DeleteFunc(slices.Clone(r.Pending), func(ref string) bool { return cacheKey(ref) == key })
		d.putLocked(id, r)
	}
	d.saveLocked()
}
