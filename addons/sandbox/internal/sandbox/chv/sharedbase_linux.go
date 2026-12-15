//go:build linux

package chv

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
)

// A sandbox that shares its lower tree has, in place of a full dir/lower, the
// base of the cache on the first share and dir/delta on the second: the paths
// that changed since the base and whiteouts for those that are gone. The guest
// stacks the delta over the base. The upper layer, the checkpoint and the
// commit are those of any sandbox. dir/lower stays empty, for a refresh that
// has to copy after all.

const deltaDir = "delta"

var errNoDelta = errors.New("the guest agent in the image cannot stack a layer on a shared tree; use a newer guest image")

// newDelta fills an empty folder name in the session folder with the layer
// that brings a base to the current view. See sharedbase.Cache.Layer. With
// build it takes another base than from, which it builds when there is none.
func (s *sbx) newDelta(ctx context.Context, name string, from *sharedbase.Base, build bool) (sharedbase.Layered, error) {
	delta := filepath.Join(s.dir, name)
	if err := os.RemoveAll(delta); err != nil {
		return sharedbase.Layered{}, err
	}
	if err := os.Mkdir(delta, 0o755); err != nil { // #nosec G301 -- the root of a layer the sandbox reads
		return sharedbase.Layered{}, err
	}
	// The mode is that of /workspace: the umask must not narrow it.
	if err := os.Chmod(delta, 0o755); err != nil { // #nosec G302 -- as above
		return sharedbase.Layered{}, err
	}
	scratch := filepath.Join(s.dir, "scratch")
	if build {
		return s.b.bases.Rebase(ctx, s.env.Store, s.st.View, s.dir, delta, scratch, *from)
	}
	return s.b.bases.Layer(ctx, s.env.Store, s.st.View, s.dir, delta, scratch, from)
}

// startShared boots a new sandbox on a shared base. On an error the caller
// calls dropShared and copies the files.
func (s *sbx) startShared(ctx context.Context) error {
	if s.b.bases == nil {
		return errors.New("this backend has no folder for shared trees")
	}
	// Do not build a base for an image that is known not to use it.
	if _, no := s.b.noDelta.Load(s.img.Ref); no {
		return errNoDelta
	}
	started := time.Now()
	if err := os.Mkdir(filepath.Join(s.dir, "lower"), 0o700); err != nil {
		return err
	}
	l, err := s.newDelta(ctx, deltaDir, nil, false)
	if err != nil {
		return err
	}
	s.st.Shared, s.st.Base = &l.Base, l.Delta.Rev
	if sy, ok := s.env.Store.(sandbox.Syncer); ok {
		sy.Synced(l.Delta.Rev)
	}
	if err := s.st.save(s.dir); err != nil {
		return err
	}
	if err := s.boot(ctx); err != nil {
		if errors.Is(err, errNoDelta) {
			s.b.noDelta.Store(s.img.Ref, true)
		}
		return err
	}
	log.Printf("chv: sandbox %s shares a base: %d changed paths (%d files) above it, ready in %s", s.id, l.Delta.Paths, l.Delta.Files, time.Since(started).Round(time.Millisecond))
	return nil
}

// dropShared undoes what startShared did. boot has stopped what it started.
func (s *sbx) dropShared() error {
	if s.st.Shared != nil {
		s.b.bases.Release(s.st.Shared.Dir, s.dir)
	}
	s.st.Shared, s.st.Base = nil, 0
	return errors.Join(os.RemoveAll(filepath.Join(s.dir, deltaDir)), os.RemoveAll(filepath.Join(s.dir, "lower")))
}

// refreshShared is the refresh of a sandbox on a shared base: a new delta,
// over the same base or a newer one, and a new, empty upper image. The caller
// holds op, mu and the folder lock, and the guest is stopped. done false means
// that sharing failed and the caller copies the whole view, after which the
// sandbox shares no more.
func (s *sbx) refreshShared(ctx context.Context, upper, upperNew, upperOld string) (done bool, err error) {
	started := time.Now()
	cur := *s.st.Shared
	delta, deltaNew, deltaOld := filepath.Join(s.dir, deltaDir), filepath.Join(s.dir, deltaDir+".new"), filepath.Join(s.dir, deltaDir+".old")
	var l sharedbase.Layered
	serr := errors.New("this backend has no folder for shared trees")
	if s.b.bases != nil {
		serr = sandbox.UnderSyncBudget(ctx, func(ctx context.Context) (err error) {
			l, err = s.newDelta(ctx, deltaDir+".new", &cur, false)
			return err
		})
	}
	// A base is built outside the time limit of a refresh by path: it costs
	// what the full copy does, which has none. So does one for a delta that
	// could not be read in time: over the old base it would run out of time
	// again at every refresh.
	if errors.Is(serr, sharedbase.ErrNeedBase) || errors.Is(serr, sandbox.ErrSyncBudget) && ctx.Err() == nil {
		l, serr = s.newDelta(ctx, deltaDir+".new", &cur, true)
	}
	// release lets go of a base that newDelta acquired and is not used.
	release := func() {
		if l.Base.Dir != "" && l.Base.Dir != cur.Dir {
			s.b.bases.Release(l.Base.Dir, s.dir)
		}
	}
	switch {
	case serr == nil:
	case ctx.Err() != nil:
		release()
		_ = os.RemoveAll(deltaNew)
		return true, errors.Join(fmt.Errorf("chv: refresh: %w", serr), s.revive(ctx))
	default:
		_ = os.RemoveAll(deltaNew)
		log.Printf("chv: sandbox %s stops sharing and copies all the files: %v", s.id, serr)
		return false, nil
	}
	if err := errors.Join(os.RemoveAll(deltaOld), s.b.mkUpper(ctx, upperNew, s.st.Disk)); err != nil {
		release()
		_ = os.RemoveAll(deltaNew)
		_ = os.RemoveAll(upperNew)
		return true, errors.Join(fmt.Errorf("chv: refresh: %w", err), s.revive(ctx))
	}
	moves := [][2]string{{delta, deltaOld}, {deltaNew, delta}, {upper, upperOld}, {upperNew, upper}}
	if renameErr, undoErr := s.renameAll(moves); renameErr != nil {
		release()
		if undoErr != nil {
			s.gone = true
			return true, errors.Join(sandbox.ErrGone, fmt.Errorf("chv: refresh: %w", renameErr), undoErr)
		}
		_ = os.RemoveAll(deltaNew)
		_ = os.RemoveAll(upperNew)
		return true, errors.Join(fmt.Errorf("chv: refresh: %w", renameErr), s.revive(ctx))
	}
	oldSt := s.st
	s.st.Shared, s.st.Base, s.st.Own, s.st.Index = &l.Base, l.Delta.Rev, nil, sandbox.UpperIndex{}
	fail := func(cause error) (bool, error) {
		release()
		return true, s.abandon(moves, oldSt, cause)
	}
	if err := s.st.save(s.dir); err != nil {
		return fail(fmt.Errorf("chv: refresh: saving the state: %w", err))
	}
	if err := s.boot(ctx); err != nil {
		return fail(fmt.Errorf("chv: refresh: the new guest did not boot: %w", err))
	}
	if sy, ok := s.env.Store.(sandbox.Syncer); ok {
		sy.Synced(l.Delta.Rev)
	}
	if l.Base.Dir != cur.Dir {
		s.b.bases.Release(cur.Dir, s.dir)
	}
	log.Printf("chv: sandbox %s refreshed %d changed paths (%d files) above its base in %s", s.id, l.Delta.Paths, l.Delta.Files, time.Since(started).Round(time.Millisecond))
	if err := errors.Join(os.RemoveAll(deltaOld), os.RemoveAll(upperOld)); err != nil {
		return true, fmt.Errorf("chv: refresh: the new guest runs, but the old files stay: %w", err)
	}
	return true, nil
}
