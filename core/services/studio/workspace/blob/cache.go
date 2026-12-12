package blob

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Cache keeps copies of the blobs of a filesystem store on a local disk, for
// a store on a network disk, so that LinkTo does not read the same bytes over
// the network again. Only LinkTo reads it. The store stays the authority, and
// the caller has checked access to a file before it asks for its blob.
//
// The cache works only in a folder of its own, which it makes and marks below
// the folder the operator names. It changes the mode of nothing and removes
// nothing outside it.
//
// An entry is named by the hash of its bytes, is published by a rename, and is
// hashed again each time it is copied out, so a damaged entry is never served.
// A file handed out is always a copy, never a link to an entry.
//
// Several processes can share one folder. Each counts its own writes and
// sweeps, so the folder can pass the limit by about a tenth per process before
// the next sweep.
type Cache struct {
	base     string // the folder the operator named
	maxBytes func() int64
	disk     DiskSpace
	idle     time.Duration

	mu      sync.Mutex
	filling map[string]chan struct{}
	added   int64 // bytes published since the last sweep

	sweeping sync.Mutex
	// broken is set after a folder that cannot be used was logged, so one
	// tree does not log it once per file.
	broken atomic.Bool
}

// DiskSpace tells the free and total bytes of the disk that holds path.
type DiskSpace func(path string) (free, total uint64, err error)

// CacheIdleTTL is how long an entry stays after its last use. It bounds how
// long the bytes of a deleted blob can stay on a host that did not delete it:
// no view refers to a deleted blob, so nothing uses its entry again.
const CacheIdleTTL = 24 * time.Hour

const (
	// cacheFolder is the folder of the cache below the one the operator names,
	// and cacheMarker the file that says the cache made it.
	cacheFolder = "localai-blob-cache"
	cacheMarker = ".localai-blob-cache"

	cacheSweepEvery = 10 * time.Minute
	cacheTmpTTL     = time.Hour
	cacheTmpDir     = "tmp"
	cacheTmpPrefix  = "fill-"

	// The cache leaves a tenth of the disk free, and never asks for more.
	cacheFreeShare        = 10
	cacheFreeMax   uint64 = 5 << 30
)

// NewCache returns a cache below dir. maxBytes is read at each use, so a
// change of the setting applies at once: above zero it is the limit, zero
// means that nothing is read or added and the entries age out, and below zero
// means off, and the next sweep removes the entries. disk may be nil, and then
// the free space is not watched.
func NewCache(dir string, maxBytes func() int64, disk DiskSpace) *Cache {
	return &Cache{base: dir, maxBytes: maxBytes, disk: disk, idle: CacheIdleTTL, filling: map[string]chan struct{}{}}
}

// UseCache makes a filesystem store copy through c in LinkTo and drop the
// entry of a blob it removes. Call it before the store is used. It refuses a
// folder that is the folder of the store, is inside it or holds it. Every other
// kind of store is left as it is.
func UseCache(s Store, c *Cache) error {
	fsys, ok := s.(*fsStore)
	if !ok {
		return nil
	}
	if overlaps(c.base, fsys.root) {
		return fmt.Errorf("blob: the cache folder %q and the blob folder %q overlap", c.base, fsys.root)
	}
	fsys.cache = c
	return nil
}

// overlaps reports whether one of a and b is the other or is inside it, also
// through links and mounts of one folder at two places.
func overlaps(a, b string) bool {
	a, b = canonical(a), canonical(b)
	return within(a, b) || within(b, a)
}

// within reports whether p is dir or is below it.
func within(p, dir string) bool {
	want, werr := os.Stat(dir)
	for {
		if p == dir {
			return true
		}
		if st, err := os.Stat(p); err == nil && werr == nil && os.SameFile(st, want) {
			return true
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
}

// canonical resolves the links of the part of path that exists.
func canonical(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	rest := ""
	for p := abs; ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest)
		}
		if filepath.Dir(p) == p {
			return abs
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

func (c *Cache) enabled() bool { return c != nil && c.maxBytes() > 0 }

func (c *Cache) folder() string { return filepath.Join(c.base, cacheFolder) }

// open returns the folder of the cache, and makes it when it is missing.
func (c *Cache) open() (*os.Root, error) {
	if _, err := os.Lstat(c.folder()); errors.Is(err, os.ErrNotExist) {
		if err := c.create(); err != nil {
			return nil, err
		}
	}
	return c.openExisting()
}

// create makes the folder with its marker in it, under another name, and then
// renames it, so no process sees it without the marker.
func (c *Cache) create() error {
	if err := os.MkdirAll(c.base, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(c.base, cacheFolder+"-new-*")
	if err != nil {
		return err
	}
	marker := filepath.Join(tmp, cacheMarker)
	defer func() { // nothing is left when the rename worked
		_ = os.Remove(marker)
		_ = os.Remove(tmp)
	}()
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.folder()); err != nil {
		if _, serr := os.Lstat(c.folder()); serr != nil {
			return err // else another process made it first
		}
	}
	return nil
}

// openExisting opens the folder of the cache. It refuses one that the cache
// did not make: a link, a folder without the marker, one of another user (the
// default is below the temporary folder, where anybody can make names) or one
// that others can read.
func (c *Cache) openExisting() (*os.Root, error) {
	dir := c.folder()
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("blob: %q is not a folder", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	refuse := func(why string) (*os.Root, error) {
		_ = root.Close()
		return nil, fmt.Errorf("blob: the cache folder %q %s", dir, why)
	}
	st, err = root.Stat(".")
	if err != nil {
		return refuse(err.Error())
	}
	if m, err := root.Lstat(cacheMarker); err != nil || !m.Mode().IsRegular() {
		return refuse("was not made by the cache")
	}
	if !ownedByUs(st) {
		return refuse("belongs to another user")
	}
	if !private(st) {
		return refuse("is open to other users")
	}
	return root, nil
}

// spare is how many bytes are free beyond what the cache leaves free. It is
// negative on a disk that is too full.
func (c *Cache) spare() int64 {
	if c.disk == nil {
		return 1 << 62
	}
	free, total, err := c.disk(c.folder())
	if err != nil {
		return 1 << 62
	}
	floor := min(total/cacheFreeShare, cacheFreeMax)
	return int64(min(free, 1<<62)) - int64(floor) // #nosec G115 -- both are far below 2^63
}

func entryName(sha string) string { return path.Join(sha[0:2], sha[2:4], sha) }

// source is the store behind the cache.
type source interface {
	// read returns the bytes of a blob and how many they are.
	read(ctx context.Context, sha string) (io.ReadCloser, int64, error)
	// holds reports whether the blob is still stored.
	holds(sha string) bool
}

// linkTo makes name in dir a copy of the blob sha, from the cache when it can
// and from src otherwise. A fault of the cache is not an error: the file then
// comes from src, as without a cache.
func (c *Cache) linkTo(ctx context.Context, sha string, dir *os.Root, name string, src source) error {
	if !validSHA(sha) {
		return workspace.ErrNotFound
	}
	direct := func() error { return copyFromSource(ctx, sha, dir, name, src, nil) }
	root, err := c.open()
	if err != nil {
		if !c.broken.Swap(true) {
			xlog.Warn("workspace: blob cache unavailable", "error", err)
		}
		return direct()
	}
	c.broken.Store(false)
	defer func() { _ = root.Close() }()

	if done, err := c.fromEntry(ctx, root, sha, dir, name); done {
		return err
	}
	// A request that promised to keep nothing adds no copy of its content, and
	// a full disk takes none. Neither waits for another reader.
	if !privacy.Allows(ctx, privacy.StoreContent) || c.spare() <= 0 {
		return direct()
	}
	// One reader of the store for each blob: the others wait and then copy
	// the entry. A tree often holds the same bytes many times.
	busy, release := c.claim(sha)
	if busy != nil {
		select {
		case <-busy:
		case <-ctx.Done():
			return ctx.Err()
		}
		// With no entry, the blob cannot be kept: all who waited read it at
		// once, not one after the other.
		if done, err := c.fromEntry(ctx, root, sha, dir, name); done {
			return err
		}
		return direct()
	}
	defer release()
	if done, err := c.fromEntry(ctx, root, sha, dir, name); done {
		return err
	}
	return copyFromSource(ctx, sha, dir, name, src, &fill{c: c, root: root, release: release})
}

// claim makes the caller the reader of sha and returns its release, or
// returns the channel that closes when the current reader releases.
func (c *Cache) claim(sha string) (<-chan struct{}, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if busy, ok := c.filling[sha]; ok {
		return busy, nil
	}
	done := make(chan struct{})
	c.filling[sha] = done
	return nil, sync.OnceFunc(func() {
		c.mu.Lock()
		delete(c.filling, sha)
		c.mu.Unlock()
		close(done)
	})
}

// fromEntry copies the entry of sha to name. done is false when there is no
// entry that holds the right bytes; then nothing is left at name.
func (c *Cache) fromEntry(ctx context.Context, root *os.Root, sha string, dir *os.Root, name string) (done bool, err error) {
	entry := entryName(sha)
	in, err := root.Open(entry)
	if err != nil {
		return false, nil
	}
	defer func() { _ = in.Close() }()
	out, err := create(dir, name)
	if err != nil {
		return true, err
	}
	h := sha256.New()
	// The hash sees what was read, so it tells apart a damaged entry from a
	// failed write.
	read := &errReader{r: contextReader{ctx: ctx, r: in}}
	_, err = io.Copy(out, io.TeeReader(read, h))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) == sha {
		now := time.Now()
		_ = root.Chtimes(entry, now, now) // the time of the last use
		return true, nil
	}
	_ = dir.Remove(name)
	if err != nil && (read.err == nil || ctx.Err() != nil) {
		return true, err
	}
	xlog.Warn("workspace: dropped a damaged blob cache entry", "sha", sha, "error", err)
	_ = root.Remove(entry)
	return false, nil
}

// create makes the new file of a LinkTo.
func create(dir *os.Root, name string) (*os.File, error) {
	return dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
}

// errReader keeps the error of its source.
type errReader struct {
	r   io.Reader
	err error
}

func (r *errReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// fill writes a new entry while the bytes go to the caller. Its writes never
// fail: a full or broken cache disk must not fail the copy. As soon as it is
// known that there will be no entry, it releases those who wait for one.
type fill struct {
	c       *Cache
	root    *os.Root
	release func()
	f       *os.File
	name    string
	size    int64
	err     error
}

// start makes the temporary file for a blob of size bytes.
func (w *fill) start(size int64) {
	// One large file must not push out most of the others.
	if size > w.c.maxBytes()/8 || size > w.c.spare() {
		w.release()
		return
	}
	if w.err = w.root.MkdirAll(cacheTmpDir, 0o700); w.err == nil {
		// Unique among all processes that share the folder.
		var id [16]byte
		_, _ = rand.Read(id[:])
		w.name = path.Join(cacheTmpDir, cacheTmpPrefix+hex.EncodeToString(id[:]))
		w.f, w.err = w.root.OpenFile(w.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	}
	if w.err != nil {
		w.release()
	}
}

func (w *fill) Write(p []byte) (int, error) {
	if w.f != nil && w.err == nil {
		var n int
		n, w.err = w.f.Write(p)
		w.size += int64(n)
		if w.err != nil {
			w.release()
		}
	}
	return len(p), nil
}

// publish gives the entry its name. An entry is not synced: a copy that a
// power cut damaged fails its hash and is fetched again.
func (w *fill) publish(sha string, src source) {
	if w.f == nil {
		return
	}
	cerr := w.f.Close()
	w.f = nil
	entry := entryName(sha)
	if w.err != nil || cerr != nil ||
		w.root.MkdirAll(path.Dir(entry), 0o700) != nil || w.root.Rename(w.name, entry) != nil {
		_ = w.root.Remove(w.name)
		return
	}
	// A blob removed while it was read must not come back. Asked after the
	// rename: a removal drops the blob first and its entry second, so it
	// either is seen here or removes the entry itself, also from another
	// process.
	if !src.holds(sha) {
		_ = w.root.Remove(entry)
		return
	}
	w.c.grew(w.size)
}

func (w *fill) discard() {
	if w.f != nil {
		_ = w.f.Close()
		_ = w.root.Remove(w.name)
	}
}

// copyFromSource is the copy of LinkTo. With a fill it also adds the bytes to
// the cache, when they match the hash. Bytes that do not match are handed out
// all the same, as the store does without a cache.
func copyFromSource(ctx context.Context, sha string, dir *os.Root, name string, src source, w *fill) error {
	in, size, err := src.read(ctx, sha)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := create(dir, name)
	if err != nil {
		return err
	}
	h := sha256.New()
	to := io.Writer(out)
	if w != nil {
		w.start(size)
		defer w.discard()
		to = io.MultiWriter(out, h, w)
	}
	_, err = io.Copy(to, contextReader{ctx: ctx, r: in})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = dir.Remove(name)
		return err
	}
	if w == nil {
		return nil
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		xlog.Warn("workspace: a stored blob does not hold the bytes its name says", "sha", sha)
		return nil
	}
	w.publish(sha, src)
	return nil
}

// remove drops the entry of a blob the store removed.
func (c *Cache) remove(sha string) {
	if c == nil || !validSHA(sha) {
		return
	}
	root, err := c.openExisting()
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(entryName(sha)); err != nil && !errors.Is(err, os.ErrNotExist) {
		xlog.Warn("workspace: could not drop a blob cache entry", "sha", sha, "error", err)
	}
}

// grew sweeps after each tenth of the limit that this process added.
func (c *Cache) grew(n int64) {
	c.mu.Lock()
	c.added += n
	full := c.added > c.maxBytes()/10
	c.mu.Unlock()
	// In the caller, not in a goroutine that could outlive it. A sweep that
	// runs already is enough.
	if full && c.sweeping.TryLock() {
		defer c.sweeping.Unlock()
		c.sweepLocked()
	}
}

// Run sweeps the cache now and then until ctx ends.
func (c *Cache) Run(ctx context.Context) {
	t := time.NewTicker(cacheSweepEvery)
	defer t.Stop()
	for {
		c.Sweep()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep removes the entries that were not used for CacheIdleTTL and the
// temporary files that a stopped process left. Then it removes the least
// recently used entries until the cache is below nine tenths of the limit and
// the disk has its free space again. With the cache off it removes all
// entries. It works only in the folder the cache made.
func (c *Cache) Sweep() {
	c.sweeping.Lock()
	defer c.sweeping.Unlock()
	c.sweepLocked()
}

func (c *Cache) sweepLocked() {
	c.mu.Lock()
	c.added = 0
	c.mu.Unlock()
	root, err := c.openExisting()
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		xlog.Warn("workspace: could not sweep the blob cache", "error", err)
		return
	}
	defer func() { _ = root.Close() }()
	now := time.Now()
	// A cleaner of the temporary folder must not take the marker for unused.
	_ = root.Chtimes(cacheMarker, now, now)
	limit := c.maxBytes()
	type entry struct {
		name string
		size int64
		used time.Time
	}
	var entries []entry
	var total int64
	// Another process may remove names during the walk; skip what is gone.
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		tmp := path.Dir(p) == cacheTmpDir && strings.HasPrefix(d.Name(), cacheTmpPrefix)
		if !tmp && (!validSHA(d.Name()) || p != entryName(d.Name())) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		age := now.Sub(info.ModTime())
		switch {
		case tmp:
			if age > cacheTmpTTL {
				_ = root.Remove(p)
			}
		case limit < 0 || age > c.idle:
			_ = root.Remove(p)
		default:
			entries = append(entries, entry{name: p, size: info.Size(), used: info.ModTime()})
			total += info.Size()
		}
		return nil
	})
	keep := total
	if limit > 0 && total > limit {
		keep = limit / 10 * 9
	}
	if short := -c.spare(); short > 0 {
		keep = min(keep, total-short)
	}
	slices.SortFunc(entries, func(a, b entry) int { return a.used.Compare(b.used) })
	for _, e := range entries {
		if total <= keep {
			return
		}
		if err := root.Remove(e.name); err == nil || errors.Is(err, os.ErrNotExist) {
			total -= e.size
		}
	}
}
