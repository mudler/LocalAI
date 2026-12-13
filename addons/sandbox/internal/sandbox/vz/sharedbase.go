package vz

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// A sandbox that shares starts with dir/lower as an APFS clone of a base of
// the cache, which the guest sees as any lower tree. The clone takes disk
// space only for what differs, and it is the sandbox's own: a refresh writes
// the changed paths into it. No reference to the base stays.

// fillLower makes dir, which must not exist, hold the files of the view: a
// clone of a base when share is set and that works, else a full copy. It
// returns the revision of the files and whether they are a clone. Why a clone
// failed is left in s.cloneErr.
func (s *sbx) fillLower(ctx context.Context, v workspace.View, dir string, share bool) (int64, bool, error) {
	s.cloneErr = nil
	if share {
		started := time.Now()
		var res sandbox.SyncResult
		err := errors.New("this backend has no folder for shared trees")
		if s.b.bases != nil {
			res, err = s.b.bases.Clone(ctx, s.env.Store, v, s.dir, dir, filepath.Join(s.dir, "scratch"))
		}
		if err == nil {
			log.Printf("vz: sandbox %s cloned a shared base with %d changed paths in %s", s.id, res.Paths, time.Since(started).Round(time.Millisecond))
			return res.Rev, true, nil
		}
		if ctx.Err() != nil {
			return 0, false, err
		}
		s.cloneErr = err
		if err := os.RemoveAll(dir); err != nil {
			return 0, false, err
		}
	}
	rev, err := s.env.Store.Materialize(ctx, v, dir)
	return rev, false, err
}

// refreshInPlace replaces the changed paths of the sandbox's clone and gives
// it a new, empty upper disk. done false means that the changes cannot be
// applied by path, and the caller makes a new lower tree. The caller holds op,
// mu and the folder lock, and the guest is shut down.
//
// The lower is changed in place. A failure part way is safe: the base revision
// is not moved, so the next refresh applies the same paths again.
func (s *sbx) refreshInPlace(ctx context.Context, lower, upper, upperNew, upperOld string) (done bool, err error) {
	res, serr := sandbox.SyncLowerBudget(ctx, s.env.Store, s.st.View, s.st.Base, lower, filepath.Join(s.dir, "scratch"))
	switch {
	case serr == nil:
	case ctx.Err() != nil:
		return true, errors.Join(fmt.Errorf("vz: refresh: %w", serr), s.revive(ctx))
	default:
		// Out of time too: the changes are no smaller at the next refresh,
		// while a new clone moves to a newer base.
		if !errors.Is(serr, sandbox.ErrFullSync) {
			log.Printf("vz: sandbox %s: reading the changed paths failed, reading the whole view: %v", s.id, serr)
		}
		return false, nil
	}
	if err := mkUpper(upperNew, s.st.Disk); err != nil {
		return true, errors.Join(fmt.Errorf("vz: refresh: %w", err), s.revive(ctx))
	}
	moves := [][2]string{{upper, upperOld}, {upperNew, upper}}
	if renameErr, undoErr := s.renameAll(moves); renameErr != nil {
		if undoErr != nil {
			s.gone = true
			return true, errors.Join(sandbox.ErrGone, fmt.Errorf("vz: refresh: %w", renameErr), undoErr)
		}
		_ = os.RemoveAll(upperNew)
		return true, errors.Join(fmt.Errorf("vz: refresh: %w", renameErr), s.revive(ctx))
	}
	oldSt := s.st
	s.st.Base, s.st.Own, s.st.Index = res.Rev, nil, sandbox.UpperIndex{}
	// As Refresh does: put the old upper and state back, and give up.
	fail := func(cause error) (bool, error) {
		s.st = oldSt
		saveErr := s.st.save(s.dir)
		restoreErr := s.undoMoves(moves)
		_ = os.RemoveAll(upperNew)
		s.gone = true
		return true, errors.Join(sandbox.ErrGone, cause, saveErr, restoreErr)
	}
	if err := s.st.save(s.dir); err != nil {
		return fail(fmt.Errorf("vz: refresh: saving the state: %w", err))
	}
	if err := s.boot(ctx); err != nil {
		return fail(fmt.Errorf("vz: refresh: the new guest did not boot: %w", err))
	}
	if sy, ok := s.env.Store.(sandbox.Syncer); ok {
		sy.Synced(res.Rev)
	}
	if err := os.Remove(upperOld); err != nil {
		return true, fmt.Errorf("vz: refresh: the new guest runs, but the old files stay: %w", err)
	}
	return true, nil
}
