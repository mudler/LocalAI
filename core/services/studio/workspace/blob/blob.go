// Package blob stores the contents of workspace files by the SHA-256 of their
// bytes. The workspace keeps names, versions and access in its own store and
// refers to a file's bytes only by this hash, so the bytes can live on a local
// disk or in an object store without the workspace changing.
package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Store keeps immutable blobs named by the SHA-256 (hex) of their bytes.
type Store interface {
	// Put reads r to its end and stores the bytes. A blob that exists is not
	// written again. Over max bytes (when max is above zero) it stops and
	// returns workspace.ErrTooLarge. A durability error after publication may
	// leave a complete blob; callers must not publish metadata after any error.
	Put(ctx context.Context, r io.Reader, max int64) (sha string, size int64, err error)
	// Open returns a blob for reading and seeking. An unknown or malformed hash
	// is workspace.ErrNotFound.
	Open(ctx context.Context, sha string) (io.ReadSeekCloser, error)
	// Exists reports whether the blob is stored.
	Exists(ctx context.Context, sha string) (bool, error)
	// LinkTo makes name, a relative path in dir, a read-only file with the
	// blob's bytes. Direct filesystem stores copy to isolate tool writes;
	// other adapters may link protected cache files. name must not exist; its folder must. Every
	// step below dir goes through the root, so a link planted inside dir
	// cannot send the file elsewhere. An unknown hash is workspace.ErrNotFound.
	LinkTo(ctx context.Context, sha string, dir *os.Root, name string) error
}

// Filesystem is an optional capability for authoritative direct filesystem blobs.
// Object-store caches do not implement it. PostgreSQL uses it to coordinate
// publication with purge automatically, including non-distributed owners. It
// requires Stager: the workspace must publish a blob inside its revision lock
// and read the upload outside it.
type Filesystem interface {
	Store
	Stager
	IsFilesystem() bool
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// validSHA reports whether s is a lower-case hex SHA-256.
func validSHA(s string) bool { return shaRe.MatchString(s) }

// shaPath is the place of a blob under a root folder: ab/cd/<sha>.
func shaPath(root, sha string) string {
	return filepath.Join(root, sha[0:2], sha[2:4], sha)
}

// ingest copies r into a new temp file under dir while hashing it. The caller
// removes the file. It refuses more than max bytes when max is above zero.
func ingest(r io.Reader, max int64, dir string) (path, sha string, size int64, err error) {
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", "", 0, err
	}
	f, err := os.CreateTemp(dir, "upload-*")
	if err != nil {
		return "", "", 0, err
	}
	path = f.Name()
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(path)
			path = ""
		}
	}()
	h := sha256.New()
	src := r
	if max > 0 {
		src = io.LimitReader(r, max+1)
	}
	size, err = io.Copy(io.MultiWriter(f, h), src)
	if err != nil {
		return path, "", 0, fmt.Errorf("blob: read the upload: %w", err)
	}
	if max > 0 && size > max {
		return path, "", 0, workspace.ErrTooLarge
	}
	if err = f.Sync(); err != nil {
		return path, "", 0, err
	}
	return path, hex.EncodeToString(h.Sum(nil)), size, nil
}

// place moves a finished temp file to its final path and makes it read-only.
// A blob that is already there stays; the temp file goes.
func place(tmp, final string) error {
	if _, err := os.Stat(final); err == nil {
		return os.Remove(tmp)
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o444); err != nil { // #nosec G302 -- blobs are content addressed and read only on purpose
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		// On Windows, renaming over an existing file can report
		// "Access is denied" instead of "file exists". If the target
		// is already in place, treat it as success: another writer or
		// a previous attempt already published this blob.
		if _, serr := os.Stat(final); serr == nil {
			return os.Remove(tmp)
		}
		if errors.Is(err, os.ErrExist) {
			return os.Remove(tmp)
		}
		return err
	}
	return nil
}

// linkOrCopy makes name in dir a hard link to src, or a read-only copy when a
// link is not possible, for example across file systems. The folder of name is
// opened through dir, which refuses a link that leaves it.
func linkOrCopy(src string, dir *os.Root, name string) error {
	if !filepath.IsLocal(name) {
		return fmt.Errorf("%w: %q is not inside the folder", workspace.ErrInvalid, name)
	}
	parent, base := filepath.Split(name)
	target := dir
	if parent != "" {
		sub, err := dir.OpenRoot(filepath.Clean(parent))
		if err != nil {
			return err
		}
		defer func() { _ = sub.Close() }()
		target = sub
	}
	if err := linkInto(src, target, base); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return err
	}
	in, err := os.Open(src) // #nosec G304 -- the source is a host-owned file
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := target.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444) // #nosec G302 -- blobs are content addressed and read only on purpose
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = target.Remove(base)
		return err
	}
	return out.Close()
}

// Remover is a Store that can delete a blob. The workspace calls it after a
// purge for blobs that no node or journal row refers to. A missing blob is not
// an error.
type Remover interface {
	Remove(ctx context.Context, sha string) error
}

// DefaultGrace is how long a purge waits before it removes a blob that no row
// refers to, when the store sets no wait of its own.
const DefaultGrace = 2 * time.Minute

// Grace turns the BlobGrace option of a workspace store into the wait of
// RemoveLater: zero means DefaultGrace, a negative value means at once.
func Grace(d time.Duration) time.Duration {
	switch {
	case d == 0:
		return DefaultGrace
	case d < 0:
		return 0
	}
	return d
}

// SweepTimeout bounds one removal pass: the wait for a connection and for a
// lock, the check and the removals together.
const SweepTimeout = 30 * time.Second

// InUse tells which of shas something still refers to. A store whose answer
// must stay true until the blobs are gone, for example because the check
// holds a lock, returns a release func; RemoveLater calls it after the last
// removal. The release func may be nil.
type InUse func(ctx context.Context, shas []string) (used map[string]bool, release func(), err error)

// Keeping is inUse that also counts what held answers as in use. A nil held
// leaves inUse as it is. held is asked first and released last, so what it
// answers stays true while the blobs are removed.
func Keeping(held workspace.HeldBlobs, inUse InUse) InUse {
	if held == nil {
		return inUse
	}
	return func(ctx context.Context, shas []string) (map[string]bool, func(), error) {
		kept, releaseKept := held(shas)
		used, release, err := inUse(ctx, shas)
		done := func() {
			if release != nil {
				release()
			}
			if releaseKept != nil {
				releaseKept()
			}
		}
		if err != nil {
			return nil, done, err
		}
		for sha, ok := range kept {
			if ok {
				if used == nil {
					used = map[string]bool{}
				}
				used[sha] = true
			}
		}
		return used, done, nil
	}
}

// Sweep removes unreferenced blobs from a Store after a purge.
type Sweep struct {
	Store Store
	// Grace is the wait before the removal. It covers a Put that found the
	// blob already stored and has not yet written the row that refers to it.
	// Zero or less removes at once.
	Grace time.Duration
	InUse InUse
	// Life ends the removals that still wait for their grace, for example at
	// shutdown. Nil means they always run.
	Life context.Context
}

// RemoveLater removes the blobs in shas, but only those that InUse reports as
// free at that moment. With no grace it runs now, in ctx, and returns how many
// blobs it removed. Otherwise it runs after the grace, outside ctx and bounded
// by Life, and returns the number of blobs it will check. A Store without
// Remove keeps its blobs.
func (sw Sweep) RemoveLater(ctx context.Context, shas []string) int {
	rm, ok := sw.Store.(Remover)
	if !ok || len(shas) == 0 {
		return 0
	}
	if sw.Grace <= 0 {
		return sw.run(ctx, rm, shas)
	}
	life := sw.Life
	if life == nil {
		life = context.Background()
	}
	timer := time.NewTimer(sw.Grace)
	go func() {
		select {
		case <-timer.C:
			sw.run(life, rm, shas)
		case <-life.Done():
			timer.Stop()
		}
	}()
	return len(shas)
}

func (sw Sweep) run(ctx context.Context, rm Remover, shas []string) int {
	ctx, cancel := context.WithTimeout(ctx, SweepTimeout)
	defer cancel()
	used, release, err := sw.InUse(ctx, shas)
	if release != nil {
		defer release()
	}
	if err != nil {
		xlog.Warn("workspace: could not check the blobs of a purge", "error", err)
		return 0
	}
	n := 0
	for _, sha := range shas {
		if used[sha] {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if err := rm.Remove(ctx, sha); err != nil {
			xlog.Warn("workspace: could not remove a blob", "sha", sha, "error", err)
			continue
		}
		n++
	}
	return n
}
