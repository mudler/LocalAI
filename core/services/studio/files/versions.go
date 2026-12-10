package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// ErrNoVersions means the service cannot read earlier versions of a file: it
// was built without the blob store.
var ErrNoVersions = errors.New("files: earlier versions are not available")

// BlobOpener reads a blob by its SHA-256. The blob store of the workspace is one.
type BlobOpener interface {
	Open(ctx context.Context, sha string) (io.ReadSeekCloser, error)
}

// OpenBlob opens a blob of the workspace store by its SHA-256, for a caller
// that holds the hash from the host itself (a finished connector transfer).
// It checks no access: the caller must have proved the right to the content.
func (s *Service) OpenBlob(ctx context.Context, sha string) (io.ReadSeekCloser, error) {
	if s == nil || s.blobs == nil {
		return nil, ErrNoVersions
	}
	return s.blobs.Open(ctx, sha)
}

// blobPutter is a blob store that also takes bytes, as the one of the
// workspace does.
type blobPutter interface {
	Put(ctx context.Context, r io.Reader, max int64) (sha string, size int64, err error)
}

// stagedBlobs counts who in this process still needs a blob that no file may
// refer to.
type stagedBlobs struct {
	// gate keeps a staging apart from a removal: a staging holds it for
	// reading from the write of the bytes until the hold counts, a removal
	// holds it alone from its question until the bytes are gone.
	gate  sync.RWMutex
	mu    sync.Mutex
	holds map[string]int
}

// StageBlob stores the bytes of r and holds them until release. Over max
// bytes it returns workspace.ErrTooLarge. It gives the bytes no name: no user
// can read them, and the caller must have proved its right to them.
func (s *Service) StageBlob(ctx context.Context, r io.Reader, max int64) (sha string, size int64, release func(), err error) {
	if !s.Available() {
		return "", 0, nil, fmt.Errorf("%w: %s", ErrUnavailable, s.Unavailable())
	}
	p, ok := s.blobs.(blobPutter)
	if !ok {
		return "", 0, nil, fmt.Errorf("%w: no blob store", ErrUnavailable)
	}
	s.staged.gate.RLock()
	defer s.staged.gate.RUnlock()
	if sha, size, err = p.Put(ctx, r, max); err != nil {
		return "", 0, nil, err
	}
	return sha, size, s.hold(sha), nil
}

// HoldBlob keeps a blob that the caller already holds, for a later use: it
// stays until every hold is released. The count lives in this process.
func (s *Service) HoldBlob(sha string) (release func()) {
	s.staged.gate.RLock()
	defer s.staged.gate.RUnlock()
	return s.hold(sha)
}

func (s *Service) hold(sha string) func() {
	b := &s.staged
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.holds == nil {
		b.holds = map[string]int{}
	}
	b.holds[sha]++
	return sync.OnceFunc(func() {
		b.mu.Lock()
		b.holds[sha]--
		last := b.holds[sha] == 0
		if last {
			delete(b.holds, sha)
		}
		b.mu.Unlock()
		if r, ok := s.ws.(workspace.BlobReleaser); ok && last {
			r.ReleaseBlobs([]string{sha})
		}
	})
}

// heldBlobs is the workspace.HeldBlobs of the service.
func (s *Service) heldBlobs(shas []string) (map[string]bool, func()) {
	b := &s.staged
	b.gate.Lock()
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]bool{}
	for _, sha := range shas {
		if b.holds[sha] > 0 {
			out[sha] = true
		}
	}
	return out, b.gate.Unlock
}

// Option configures a Service.
type Option func(*Service)

// WithBlobs lets the service read earlier versions of a file. The blobs are
// only reached through the history of a path that the user can read.
func WithBlobs(b BlobOpener) Option { return func(s *Service) { s.blobs = b } }

// FileVersion is one content a file had.
type FileVersion struct {
	Rev  int64
	At   time.Time
	Kind workspace.ChangeSetKind
	// ChatID is the chat that made the change, when a chat did.
	ChatID string
	Data   []byte
}

// maxMoveHops is how many moves Versions follows back.
const maxMoveHops = 4

// Versions calls fn with the contents the file abs had, newest first, as the
// history of the user shows them, until fn returns false. It looks at most at
// limit change sets per path. A version larger than maxSize is skipped without
// reading it. When the file was moved to abs, the versions it had at its old
// path follow, so a move (a rename, or LocalAI moving a settings file into its
// folder) keeps the file's past.
func (s *Service) Versions(ctx context.Context, principal, abs string, limit int, maxSize int64, fn func(FileVersion) bool) error {
	if !s.Available() {
		return fmt.Errorf("%w: %s", ErrUnavailable, s.Unavailable())
	}
	if s.blobs == nil {
		return ErrNoVersions
	}
	cur, before, skip := abs, int64(0), ""
	for hop := 0; hop <= maxMoveHops; hop++ {
		q := workspace.HistoryQuery{Path: cur, Limit: limit, BeforeRev: before}
		if hop > 0 {
			// The old path no longer exists: ask the history of the nearest
			// folder above it that does, and keep the rows of the old path.
			q.Path, q.Limit = s.liveAncestor(ctx, principal, cur), 1000
		}
		hist, err := s.ws.History(ctx, s.Actor(principal), q)
		if err != nil {
			if hop > 0 {
				return nil
			}
			return err
		}
		from, fromRev, fromBlob := "", int64(0), ""
		for _, cs := range hist {
			for _, op := range cs.Ops {
				if op.NewPath != cur || op.Kind == workspace.OpDelete {
					continue
				}
				if op.Kind == workspace.OpMove && op.OldPath != "" && op.OldPath != cur && from == "" {
					from, fromRev, fromBlob = op.OldPath, cs.Rev, op.NewBlob
				}
				if op.NewBlob == "" {
					continue
				}
				if skip != "" && op.NewBlob == skip {
					// The move showed this content already.
					skip = ""
					continue
				}
				skip = ""
				data, err := s.readBlob(ctx, op.NewBlob, maxSize)
				if errors.Is(err, workspace.ErrTooLarge) {
					continue
				}
				if err != nil {
					return err
				}
				if !fn(FileVersion{Rev: cs.Rev, At: cs.CreatedAt, Kind: cs.Kind, ChatID: cs.ChatID, Data: data}) {
					return nil
				}
			}
		}
		if from == "" {
			return nil
		}
		cur, before, skip = from, fromRev, fromBlob
	}
	return nil
}

// liveAncestor is the nearest folder above p that the user can still read,
// at most the home.
func (s *Service) liveAncestor(ctx context.Context, principal, p string) string {
	home := session.HomePath(principal)
	for dir := path.Dir(p); ; dir = path.Dir(dir) {
		if dir == home || !strings.HasPrefix(dir, home+"/") {
			return home
		}
		if n, err := s.ws.Stat(ctx, s.Actor(principal), dir); err == nil && n.Kind == workspace.KindDir {
			return dir
		}
	}
}

func (s *Service) readBlob(ctx context.Context, sha string, maxSize int64) ([]byte, error) {
	r, err := s.blobs.Open(ctx, sha)
	if err != nil {
		return nil, fmt.Errorf("files: read an earlier version: %w", err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("files: read an earlier version: %w", err)
	}
	if int64(len(data)) > maxSize {
		return nil, workspace.ErrTooLarge
	}
	return data, nil
}
