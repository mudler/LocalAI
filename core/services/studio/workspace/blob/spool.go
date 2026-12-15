package blob

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Spool keeps copies that wait to be used once, such as a file that waits to
// be sent, apart from the blobs of the workspace. Each copy has a key of its
// own and is never shared by its content: deleting one touches no file of a
// user and no other copy. It lives in the storage that a cluster shares, so
// another frontend can read and delete it.
type Spool interface {
	// Put stores the bytes of r under a new key. Over max bytes (when max is
	// above zero) it keeps nothing and returns workspace.ErrTooLarge.
	Put(ctx context.Context, r io.Reader, max int64) (key string, size int64, err error)
	// Open returns a copy for reading and seeking. A copy that is gone, and
	// anything that is not a key, is workspace.ErrNotFound.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	// Stream reads a copy from its start, with Open's errors. Only what is
	// read is fetched, for a caller that needs no more than the start of it.
	Stream(ctx context.Context, key string) (io.ReadCloser, error)
	// Delete removes a copy. One that is gone is not an error.
	Delete(ctx context.Context, key string) error
	// Sweep removes the copies older than age, those that nobody deleted, and
	// returns how many.
	Sweep(ctx context.Context, age time.Duration) (int, error)
}

// spoolPrefix is where the copies live inside an object store.
const spoolPrefix = "workspace/spool/"

// spoolTemp starts the name of a copy that is being written.
const spoolTemp = "tmp-"

var spoolKeyRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newSpoolKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

type fsSpool struct{ dir string }

// NewFSSpool keeps the copies in dir, which holds nothing else and is made at
// the first Put.
func NewFSSpool(dir string) Spool { return fsSpool{dir: dir} }

func (s fsSpool) Put(ctx context.Context, r io.Reader, max int64) (key string, size int64, err error) {
	if err = os.MkdirAll(s.dir, 0o700); err != nil {
		return "", 0, err
	}
	f, err := os.CreateTemp(s.dir, spoolTemp+"*")
	if err != nil {
		return "", 0, err
	}
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	src := io.Reader(contextReader{ctx: ctx, r: r})
	if max > 0 {
		src = io.LimitReader(src, max+1)
	}
	if size, err = io.Copy(f, src); err != nil {
		return "", 0, err
	}
	if max > 0 && size > max {
		return "", 0, workspace.ErrTooLarge
	}
	if err = f.Close(); err != nil {
		return "", 0, err
	}
	key = newSpoolKey()
	if err = os.Rename(f.Name(), filepath.Join(s.dir, key)); err != nil {
		return "", 0, err
	}
	return key, size, nil
}

func (s fsSpool) Open(_ context.Context, key string) (io.ReadSeekCloser, error) {
	if !spoolKeyRe.MatchString(key) {
		return nil, workspace.ErrNotFound
	}
	f, err := os.Open(filepath.Join(s.dir, key)) // #nosec G304 -- the key is 32 hex characters
	if errors.Is(err, os.ErrNotExist) {
		return nil, workspace.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s fsSpool) Stream(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.Open(ctx, key)
}

func (s fsSpool) Delete(_ context.Context, key string) error {
	if !spoolKeyRe.MatchString(key) {
		return nil
	}
	if err := os.Remove(filepath.Join(s.dir, key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s fsSpool) Sweep(ctx context.Context, age time.Duration) (int, error) {
	return sweepDir(ctx, s.dir, age, func(name string) bool {
		return spoolKeyRe.MatchString(name) || strings.HasPrefix(name, spoolTemp)
	})
}

// sweepDir removes the regular files of dir, not of the folders in it, that
// ours takes and that are older than age.
func sweepDir(ctx context.Context, dir string, age time.Duration, ours func(string) bool) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff, n := time.Now().Add(-age), 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if !e.Type().IsRegular() || !ours(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			n++
		}
	}
	return n, nil
}

type objectSpool struct {
	os    storage.ObjectStore
	cache string
}

// NewObjectSpool keeps the copies in a LocalAI object store, under a prefix of
// their own. cacheDir holds nothing else: the files that pass through this
// frontend, so Open can seek.
func NewObjectSpool(o storage.ObjectStore, cacheDir string) Spool {
	return objectSpool{os: o, cache: cacheDir}
}

func (s objectSpool) Put(ctx context.Context, r io.Reader, max int64) (string, int64, error) {
	tmp, _, size, err := ingest(contextReader{ctx: ctx, r: r}, max, s.cache)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = os.Remove(tmp) }()
	f, err := os.Open(tmp) // #nosec G304 -- the path is a file of the local spool cache
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	key := newSpoolKey()
	if err := s.os.Put(ctx, spoolPrefix+key, f); err != nil {
		_ = s.os.Delete(context.WithoutCancel(ctx), spoolPrefix+key)
		return "", 0, err
	}
	return key, size, nil
}

// downloaded is a local copy that goes when it is closed.
type downloaded struct{ *os.File }

func (d downloaded) Close() error {
	err := d.File.Close()
	_ = os.Remove(d.Name())
	return err
}

func (s objectSpool) Stream(ctx context.Context, key string) (io.ReadCloser, error) {
	if !spoolKeyRe.MatchString(key) {
		return nil, workspace.ErrNotFound
	}
	ok, err := s.os.Exists(ctx, spoolPrefix+key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, workspace.ErrNotFound
	}
	return s.os.Get(ctx, spoolPrefix+key)
}

func (s objectSpool) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	body, err := s.Stream(ctx, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	tmp, _, _, err := ingest(body, 0, s.cache)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(tmp) // #nosec G304 -- the path is a file of the local spool cache
	if err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return downloaded{f}, nil
}

func (s objectSpool) Delete(ctx context.Context, key string) error {
	if !spoolKeyRe.MatchString(key) {
		return nil
	}
	return s.os.Delete(ctx, spoolPrefix+key)
}

func (s objectSpool) Sweep(ctx context.Context, age time.Duration) (int, error) {
	// A local file stays only when the process stopped while it had it.
	if _, err := sweepDir(ctx, s.cache, age, func(string) bool { return true }); err != nil {
		return 0, err
	}
	keys, err := s.os.List(ctx, spoolPrefix)
	if err != nil {
		return 0, err
	}
	cutoff, n := time.Now().Add(-age), 0
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		key, ok := strings.CutPrefix(filepath.ToSlash(k), spoolPrefix)
		if !ok || !spoolKeyRe.MatchString(key) {
			continue
		}
		meta, err := s.os.Head(ctx, spoolPrefix+key)
		if err != nil || !meta.LastModified.Before(cutoff) {
			continue // gone meanwhile, or still in use
		}
		if err := s.os.Delete(ctx, spoolPrefix+key); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
