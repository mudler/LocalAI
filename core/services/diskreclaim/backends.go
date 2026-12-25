package diskreclaim

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BackendBuildIdle is how long a previous build must be untouched before the
// tier lists it. An upgrade that is still settling, or a person who is about
// to roll back, has touched it more recently.
const BackendBuildIdle = 24 * time.Hour

// previousBuildSuffixes name the directories that an install or an upgrade
// leaves next to a live backend: the build it replaced, and a build that did
// not start (see gallery.SweepSwapLeftovers).
var previousBuildSuffixes = []string{".backup", ".install-backup", ".failed"}

// keptMarker marks a previous build that a later upgrade moved aside:
// "<backend>.backup.kept-<time>".
const keptMarker = ".backup.kept-"

// BackendsSource is the backends tier: older builds of a backend that sit
// next to the live build. It never touches the live backend directory, and it
// lists a previous build only when the live build is there (a previous build
// without one may be the only copy), the backend is not in use and nothing in
// it changed for BackendBuildIdle.
type BackendsSource struct {
	// BackendsPath is the directory that holds the backends.
	BackendsPath string
	// InUse reports that a loaded model runs this backend now, or that an
	// install or upgrade of it is going on. Nil: nothing is in use.
	InUse func(backend string) bool
	// Idle is the minimum silence; BackendBuildIdle when 0.
	Idle time.Duration
	Now  func() time.Time
}

// Tier is TierBackends.
func (s *BackendsSource) Tier() Tier { return TierBackends }

func (s *BackendsSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *BackendsSource) idle() time.Duration {
	if s.Idle > 0 {
		return s.Idle
	}
	return BackendBuildIdle
}

// backendOf returns the live backend a previous-build directory name belongs
// to, or "" when the name is not one of a previous build.
func backendOf(name string) string {
	if i := strings.LastIndex(name, keptMarker); i > 0 {
		return name[:i]
	}
	for _, suf := range previousBuildSuffixes {
		if strings.HasSuffix(name, suf) && len(name) > len(suf) {
			return strings.TrimSuffix(name, suf)
		}
	}
	return ""
}

// Candidates lists the previous builds, the oldest first.
func (s *BackendsSource) Candidates(context.Context) ([]Candidate, error) {
	entries, err := os.ReadDir(s.BackendsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	now := s.now()
	var out []Candidate
	for _, e := range entries {
		backend := backendOf(e.Name())
		if backend == "" || !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(s.BackendsPath, backend)); err != nil || !fi.IsDir() {
			continue // no live build: this may be the only copy
		}
		if s.InUse != nil && s.InUse(backend) {
			continue
		}
		path := filepath.Join(s.BackendsPath, e.Name())
		size, newest := treeInfo(path, now)
		if newest.IsZero() || now.Sub(newest) < s.idle() {
			continue
		}
		out = append(out, Candidate{ID: e.Name(), Size: size, LastUsed: newest,
			Reason: "previous build of backend " + backend, Ref: path})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastUsed.Before(out[j].LastUsed) })
	return out, nil
}

// Delete removes one previous build, after it checks the name and the live
// build again.
func (s *BackendsSource) Delete(_ context.Context, c Candidate) error {
	path, ok := c.Ref.(string)
	if !ok {
		return nil
	}
	backend := backendOf(filepath.Base(path))
	if backend == "" || filepath.Dir(path) != filepath.Clean(s.BackendsPath) {
		return ErrSkipped
	}
	if s.InUse != nil && s.InUse(backend) {
		return ErrSkipped
	}
	if _, err := os.Lstat(filepath.Join(s.BackendsPath, backend)); err != nil {
		return ErrSkipped
	}
	if _, newest := treeInfo(path, s.now()); !newest.IsZero() && s.now().Sub(newest) < s.idle() {
		return ErrSkipped
	}
	return removeBelow(s.BackendsPath, path)
}
