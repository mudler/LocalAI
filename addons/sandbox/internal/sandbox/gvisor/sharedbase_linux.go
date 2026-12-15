package gvisor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
)

// A sandbox that shares its lower tree has, in place of a full dir/lower, the
// base of the cache as lower and dir/delta above it: the paths that changed
// since the base and whiteouts for those that are gone. The upper layer, the
// checkpoint and the commit are those of any sandbox. dir/lower stays empty,
// for a refresh that has to copy after all.

const deltaDir = "delta"

var errNoDelta = errors.New("the guest agent in the image cannot stack a layer on a shared tree; use a newer guest image")

// mountPoint makes the folder for a bind mount in the unpacked image: the
// root is read-only for runsc, and an image that an earlier version unpacked
// lacks it. The image is not trusted, so nothing is made outside it.
func mountPoint(root, guest string) (err error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	return r.MkdirAll(strings.TrimPrefix(guest, "/"), 0o755)
}

// newDelta fills an empty folder name in the session folder with the layer
// that brings a base to the current view. See sharedbase.Cache.Layer.
func (s *sbx) newDelta(ctx context.Context, name string, from *sharedbase.Base, build bool) (sharedbase.Layered, error) {
	delta := filepath.Join(s.dir, name)
	if err := removeAll(delta); err != nil {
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
	log.Printf("gvisor: sandbox %s shares a base: %d changed paths (%d files) above it, ready in %s", s.id, l.Delta.Paths, l.Delta.Files, time.Since(started).Round(time.Millisecond))
	return nil
}

// dropShared undoes what startShared did.
func (s *sbx) dropShared() error {
	if s.in != nil {
		s.stopInst(s.in)
		s.in = nil
	}
	if s.st.Shared != nil {
		s.b.bases.Release(s.st.Shared.Dir, s.dir)
	}
	s.st.Shared, s.st.Base = nil, 0
	return errors.Join(removeAll(filepath.Join(s.dir, deltaDir)), removeAll(filepath.Join(s.dir, "lower")),
		os.Mkdir(filepath.Join(s.dir, "lower"), 0o700))
}

// refreshShared is the refresh of a sandbox on a shared base: a new delta,
// over the same base or a newer one, and a new, empty upper layer. The caller
// holds op, mu and the folder lock, and the instance is stopped. done false
// means that sharing failed and the caller copies the whole view, after which
// the sandbox shares no more.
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
		_ = removeAll(deltaNew)
		return true, errors.Join(fmt.Errorf("gvisor: refresh: %w", serr), s.revive(ctx))
	default:
		_ = removeAll(deltaNew)
		log.Printf("gvisor: sandbox %s stops sharing and copies all the files: %v", s.id, serr)
		return false, nil
	}
	if err := errors.Join(removeAll(deltaOld), os.Mkdir(upperNew, 0o700)); err != nil {
		release()
		return true, errors.Join(fmt.Errorf("gvisor: refresh: %w", err), s.revive(ctx))
	}
	moves := [][2]string{{delta, deltaOld}, {deltaNew, delta}, {upper, upperOld}, {upperNew, upper}}
	if renameErr, undoErr := s.renameAll(moves); renameErr != nil {
		release()
		if undoErr != nil {
			s.gone = true
			return true, errors.Join(sandbox.ErrGone, fmt.Errorf("gvisor: refresh: %w", renameErr), undoErr)
		}
		_ = removeAll(upperNew)
		return true, errors.Join(fmt.Errorf("gvisor: refresh: %w", renameErr), s.revive(ctx))
	}
	oldSt := s.st
	s.st.Shared, s.st.Base, s.st.Own, s.st.Index = &l.Base, l.Delta.Rev, nil, sandbox.UpperIndex{}
	fail := func(cause error) (bool, error) {
		release()
		return true, s.abandon(moves, oldSt, cause)
	}
	if err := s.st.save(s.dir); err != nil {
		return fail(fmt.Errorf("gvisor: refresh: saving the state: %w", err))
	}
	bootCtx, cancelBoot := context.WithTimeout(context.WithoutCancel(ctx), bootBudget)
	defer cancelBoot()
	if err := s.boot(bootCtx); err != nil {
		return fail(fmt.Errorf("gvisor: refresh: the new sandbox did not start: %w", err))
	}
	if sy, ok := s.env.Store.(sandbox.Syncer); ok {
		sy.Synced(l.Delta.Rev)
	}
	s.diskFull.Store(false)
	if l.Base.Dir != cur.Dir {
		s.b.bases.Release(cur.Dir, s.dir)
	}
	log.Printf("gvisor: sandbox %s refreshed %d changed paths (%d files) above its base in %s", s.id, l.Delta.Paths, l.Delta.Files, time.Since(started).Round(time.Millisecond))
	if err := errors.Join(removeAll(deltaOld), removeAll(upperOld)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true, fmt.Errorf("gvisor: refresh: the new sandbox runs, but the old folders stay: %w", err)
	}
	return true, nil
}
