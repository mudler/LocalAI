package workspace

import (
	"context"
	"os"
	"path"
	"slices"
	"strings"
)

// DeltaSet is what one change set touched, in the terms of a view: slash paths
// relative to the root of the tree Materialize builds ("<at>/<rest>"). A path
// that is a mount point stands for the whole mount.
type DeltaSet struct {
	Rev   int64
	Paths []string
}

// Delta lists the change sets after a revision that touch a view, oldest
// first. A change set that touches nothing the view reaches is left out.
type Delta struct {
	Sets []DeltaSet
	// Truncated means the store stopped at its limit: there may be more change
	// sets than Sets, so a caller that needs them all must read the whole view.
	Truncated bool
	// Scanned is the newest revision the store read, whether or not it
	// touched the view. A caller that skips what it knows is its own may move
	// on to it. Zero: the store does not say, and the caller uses Rev.
	Scanned int64
}

// Rev returns the newest revision in the delta, or 0 when it has none.
func (d Delta) Rev() int64 {
	if len(d.Sets) == 0 {
		return 0
	}
	return d.Sets[len(d.Sets)-1].Rev
}

// Paths returns the paths of every set, without duplicates and without a path
// that lies under another one of the list, sorted. A sibling whose name sorts
// between a folder and what is under it ("dir", "dir-x.txt", "dir/new.txt")
// does not hide the nesting: each path is tested against every folder kept.
func (d Delta) Paths() []string {
	var all []string
	for _, s := range d.Sets {
		all = append(all, s.Paths...)
	}
	slices.Sort(all)
	all = slices.Compact(all)
	kept := make(map[string]bool, len(all))
	var out []string
	for _, p := range all {
		if underKept(kept, p) {
			continue
		}
		kept[p] = true
		out = append(out, p)
	}
	return out
}

// underKept reports whether p or a folder above it is in kept.
func underKept(kept map[string]bool, p string) bool {
	for q := p; q != "" && q != "." && q != "/"; {
		if kept[q] {
			return true
		}
		i := strings.LastIndex(q, "/")
		if i < 0 {
			break
		}
		q = q[:i]
	}
	return false
}

// DeltaStore is a Store that can tell what changed in a view, and build only
// some paths of it. A holder of a materialized tree uses it to bring the tree
// up to date without reading the whole view again. Every Store of this
// package is one; a Store that is not makes the caller read the whole view.
type DeltaStore interface {
	Store
	// ViewDelta lists the change sets after since that touch v, at most limit.
	ViewDelta(ctx context.Context, v View, since int64, limit int) (Delta, error)
	// MaterializePaths builds the given paths of v in dir, with the folders
	// above them, as Materialize builds them, and returns the revision it
	// read. A path that no longer exists in the view is not built. dir must be
	// empty or missing.
	MaterializePaths(ctx context.Context, v View, dir string, paths []string) (int64, error)
}

// RootPathStore is a RootStore that also builds only some paths, through the
// open folder, as MaterializeRoot does. The stores of this package implement
// it.
type RootPathStore interface {
	RootStore
	// MaterializeRootPaths builds the given paths of v in dir, which must be
	// empty, and returns the revision it read.
	MaterializeRootPaths(ctx context.Context, v View, dir *os.Root, paths []string) (int64, error)
}

// CheckViewPaths validates paths that name parts of a materialized view: each
// must be a clean relative slash path with no empty, dot or dot-dot segment.
func CheckViewPaths(paths []string) error {
	for _, p := range paths {
		if _, err := mountPoint(p); err != nil {
			return ErrInvalid
		}
	}
	return nil
}

// maxDeltaPages bounds how many pages of the journal ViewDeltaOf reads to
// find change sets that touch the view.
const maxDeltaPages = 50

// deltaPageSize is how many change sets ViewDeltaOf asks the journal for at once.
const deltaPageSize = 200

// Purger stores also tell ViewDeltaOf where their history has a gap.
type purgeMarked interface {
	// PurgedRev is the revision of the last purge that may have removed
	// something that was in a mount of v, at that time or before it, or 0.
	// A store that cannot tell for a purge counts it for every view.
	PurgedRev(ctx context.Context, v View) (int64, error)
}

// ViewDeltaOf is the ViewDelta of a store that keeps a journal: it maps the
// operations of ChangesSince into the terms of v. The journal holds every
// change set of the actor, so it reads page after page past the ones that
// touch nothing of the view, and stops at limit change sets that do. Delta is
// Truncated when it stopped at that limit, or after maxDeltaPages pages. It is
// Truncated and names nothing when a purge of something v may have held came
// after since: a purge removes change sets, so the journal no longer says all
// that changed.
func ViewDeltaOf(ctx context.Context, s Store, v View, since int64, limit int) (Delta, error) {
	d, err := viewDelta(ctx, s, v, since, limit)
	if err != nil {
		return Delta{}, err
	}
	// After the journal is read, so that a purge during the reading counts.
	if p, ok := s.(purgeMarked); ok {
		purged, err := p.PurgedRev(ctx, v)
		if err != nil {
			return Delta{}, err
		}
		if since < purged {
			return Delta{Truncated: true}, nil
		}
	}
	return d, nil
}

// viewDelta is ViewDeltaOf as far as the journal goes.
func viewDelta(ctx context.Context, s Store, v View, since int64, limit int) (Delta, error) {
	pts, err := CheckMountPoints(v)
	if err != nil {
		return Delta{}, err
	}
	if limit <= 0 {
		limit = 100
	}
	var d Delta
	pageSize := min(limit, deltaPageSize)
	for page := 0; ; page++ {
		sets, err := s.ChangesSince(ctx, v.Actor, since, pageSize)
		if err != nil {
			return Delta{}, err
		}
		for _, cs := range sets {
			if p := ViewPaths(v, pts, cs); len(p) > 0 {
				d.Sets = append(d.Sets, DeltaSet{Rev: cs.Rev, Paths: p})
			}
			since, d.Scanned = cs.Rev, cs.Rev
			if len(d.Sets) >= limit {
				d.Truncated = true
				return d, nil
			}
		}
		if len(sets) < pageSize { // the end of the journal
			return d, nil
		}
		if page+1 >= maxDeltaPages {
			d.Truncated = true
			return d, nil
		}
	}
}

// ViewPaths maps the paths that the operations of cs name to the terms of v:
// the paths of the tree Materialize builds. pts is CheckMountPoints(v). A path
// outside every readable mount is dropped. A path above a mount, such as a
// moved or deleted parent folder, stands for the whole mount.
func ViewPaths(v View, pts map[int]string, cs ChangeSet) []string {
	set := map[string]bool{}
	for _, op := range cs.Ops {
		for _, p := range []string{op.OldPath, op.NewPath} {
			if p == "" {
				continue
			}
			p = path.Clean("/" + p)
			for i, m := range v.Mounts {
				at, ok := pts[i]
				if !ok {
					continue
				}
				root := path.Clean("/" + m.Path)
				switch {
				case p == root || isUnder(root, p):
					set[at] = true // the mount itself, or a folder above it
				case isUnder(p, root):
					set[path.Join(at, strings.TrimPrefix(p, strings.TrimSuffix(root, "/")+"/"))] = true
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// isUnder reports whether p is strictly below dir.
func isUnder(p, dir string) bool {
	if dir == "/" {
		return p != "/"
	}
	return strings.HasPrefix(p, dir+"/")
}

// PathKeeper returns the test a store applies to the items of a view to build
// only paths: an item is kept when it is one of the paths, lies under one, or
// is a folder above one. Items are slash or OS paths relative to the tree.
func PathKeeper(paths []string) func(item string) bool {
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		clean = append(clean, strings.Trim(path.Clean("/"+p), "/"))
	}
	return func(item string) bool {
		item = strings.Trim(path.Clean("/"+strings.ReplaceAll(item, string(os.PathSeparator), "/")), "/")
		for _, p := range clean {
			if p == "" || item == p || strings.HasPrefix(item, p+"/") || strings.HasPrefix(p, item+"/") {
				return true
			}
		}
		return false
	}
}
