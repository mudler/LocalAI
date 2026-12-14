package files

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// Staged files are copies that wait to be sent, in the spool of the storage
// and not among the files of anyone. Whoever finishes or gives up on a send
// deletes its copy; the sweep removes those that a stopped process left.

const (
	// StagedMaxAge is the age at which the sweep takes a copy for an orphan.
	StagedMaxAge = 24 * time.Hour
	stagedSweeps = time.Hour
)

// WithSpool lets the service stage files. Without it StageFile and the rest
// return ErrUnavailable.
func WithSpool(s blob.Spool) Option { return func(f *Service) { f.spool = s } }

func (s *Service) staging() (blob.Spool, error) {
	if !s.Available() || s.spool == nil {
		return nil, fmt.Errorf("%w: no storage for staged files", ErrUnavailable)
	}
	return s.spool, nil
}

// StageFile copies the bytes of r under a new key. Over max bytes it returns
// workspace.ErrTooLarge. No user can read the copy: the caller must have
// proved its right to the bytes, and deletes the copy when it is done.
func (s *Service) StageFile(ctx context.Context, r io.Reader, max int64) (key string, size int64, err error) {
	sp, err := s.staging()
	if err != nil {
		return "", 0, err
	}
	return sp.Put(ctx, r, max)
}

// OpenStaged opens a staged copy; workspace.ErrNotFound when it is gone.
func (s *Service) OpenStaged(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	sp, err := s.staging()
	if err != nil {
		return nil, err
	}
	return sp.Open(ctx, key)
}

// StreamStaged reads a staged copy from its start without fetching the whole
// of it; workspace.ErrNotFound when it is gone.
func (s *Service) StreamStaged(ctx context.Context, key string) (io.ReadCloser, error) {
	sp, err := s.staging()
	if err != nil {
		return nil, err
	}
	return sp.Stream(ctx, key)
}

// DeleteStaged removes a staged copy. One that is gone is not an error.
func (s *Service) DeleteStaged(ctx context.Context, key string) error {
	sp, err := s.staging()
	if err != nil {
		return err
	}
	return sp.Delete(ctx, key)
}

// SweepStaged removes the copies older than age.
func (s *Service) SweepStaged(ctx context.Context, age time.Duration) (int, error) {
	sp, err := s.staging()
	if err != nil {
		return 0, err
	}
	return sp.Sweep(ctx, age)
}

// RunStagedSweep removes the orphans now and every hour until ctx ends. Every
// process may run it: removing a copy twice does no harm.
func (s *Service) RunStagedSweep(ctx context.Context) {
	tick := time.NewTicker(stagedSweeps)
	defer tick.Stop()
	for {
		if _, err := s.SweepStaged(ctx, StagedMaxAge); err != nil && ctx.Err() == nil {
			xlog.Warn("Could not remove old staged files", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
