// SPDX-License-Identifier: MIT

package sharedbase

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/sdk/atomicfile"
)

// The defaults of the limits of a Cache.
const (
	// DefaultMaxBytes bounds the bases on disk. A base that a sandbox uses is
	// never removed for it: instead no new base is built while the used ones
	// reach the bound, and the sandboxes copy their files.
	DefaultMaxBytes int64 = 20 << 30
	// DefaultMaxIdle is how long a base that nothing uses is kept for the next
	// sandbox. A base holds files that may since have been deleted, so it is
	// not long.
	DefaultMaxIdle = time.Hour
	// DefaultSweepEvery is how often the cache collects on its own.
	DefaultSweepEvery = 10 * time.Minute
)

var (
	// ErrNotShareable means the store cannot name the content of a view, as
	// with a host that is too old.
	ErrNotShareable = errors.New("sharedbase: the host cannot name the content of the files")
	// ErrFull means the bases in use reach the bound of the cache.
	ErrFull = errors.New("sharedbase: the shared bases in use reach the disk limit")
	// ErrNeedBase means a sandbox cannot keep the base it has and there is no
	// other: one must be built, which Layer does only when it is given none.
	ErrNeedBase = errors.New("sharedbase: a new base is needed")
)

// Options configures a Cache. The zero value has the defaults.
type Options struct {
	MaxBytes int64
	MaxIdle  time.Duration
	Now      func() time.Time
	// SweepEvery is how often the cache collects on its own.
	SweepEvery time.Duration
	// Clone makes a copy of a tree for Cache.Clone. nil is an APFS clone,
	// which only macOS has.
	Clone func(src, dst string) error
}

// Cache holds the bases of one backend in a folder:
//
//	<dir>/<key>/<rev>-<n>/tree    the files, built by Materialize
//	<dir>/<key>/<rev>-<n>/meta    revision and size
//	<dir>/<key>/<rev>-<n>/refs/   one file per holder
//	<dir>/tmp-*                   a base being built or removed
//
// One process owns the folder, as one backend owns its state folder.
type Cache struct {
	dir string
	o   Options

	mu    sync.Mutex // guards the folders of the bases and what follows
	build map[string]chan struct{}
	// latest is, by workspace.ViewOfKey, the last key asked for of a view.
	// A base of another history of it can not be asked for again, and may
	// hold purged files.
	latest map[string]string
	// big holds the sizes of the bases that did not fit the bound, so that
	// they are not built again in vain.
	big map[string]int64

	stop     chan struct{}
	stopOnce sync.Once
	swept    sync.WaitGroup
}

// Key is the key of the view that the base was built for.
func (b Base) Key() string { return filepath.Base(filepath.Dir(b.Dir)) }

// Base is one base of the cache.
type Base struct {
	// Dir is the folder of the base. A holder keeps it to release the base.
	Dir string
	// Tree holds the files, at revision Rev.
	Tree  string
	Rev   int64
	Bytes int64
}

type meta struct {
	Rev   int64 `json:"rev"`
	Bytes int64 `json:"bytes"`
}

var keyShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

const (
	metaName = "meta"
	refsName = "refs"
	treeName = "tree"
	tmpName  = "tmp-"
)

// Open opens the cache in dir, which it makes when missing, and removes what
// nothing references: what an earlier process left unfinished, and the bases
// of sandboxes that are gone. Call it after the sandboxes of an earlier
// process are stopped. Nothing unreferenced is kept over a restart, since the
// files of the host may have been restored to an older state meanwhile.
func Open(dir string, o Options) (*Cache, error) {
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxIdle <= 0 {
		o.MaxIdle = DefaultMaxIdle
	}
	if o.Clone == nil {
		o.Clone = cloneTree
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if o.SweepEvery <= 0 {
		o.SweepEvery = DefaultSweepEvery
	}
	c := &Cache{dir: dir, o: o, build: map[string]chan struct{}{}, big: map[string]int64{}, latest: map[string]string{}, stop: make(chan struct{})}
	c.collect(true)
	c.swept.Go(c.sweep)
	return c, nil
}

// sweep removes, from time to time, what nothing has used for long: with no
// new sandbox nothing else would.
func (c *Cache) sweep() {
	t := time.NewTicker(c.o.SweepEvery)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
			c.collect(false)
		}
	}
}

// Close stops the sweep. A nil Cache has none.
func (c *Cache) Close() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() { close(c.stop) })
	c.swept.Wait()
}

// keyOf asks the store for the key of v.
func (c *Cache) keyOf(ctx context.Context, st workspace.Store, v workspace.View) (sandbox.ViewKeyer, string, error) {
	k, ok := st.(sandbox.ViewKeyer)
	if !ok {
		return nil, "", ErrNotShareable
	}
	key, err := k.ViewKey(ctx, v)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrNotShareable, err)
	}
	// The key is a folder name, and it comes from another process.
	if !keyShape.MatchString(key) {
		return nil, "", fmt.Errorf("%w: the key is not valid", ErrNotShareable)
	}
	// A new history of the view, as after a purge: remove what was built of
	// it before.
	c.mu.Lock()
	view := workspace.ViewOfKey(key)
	old := c.latest[view]
	c.latest[view] = key
	if old != key {
		delete(c.big, old)
	}
	c.mu.Unlock()
	if old != key {
		c.collect(false)
	}
	return k, key, nil
}

// Acquire returns the newest base of the view v whose revision is above newer
// (any base with newer < 0), and builds one when there is none. It records
// holder, a folder that exists, as a user of the base. Only one base of a key
// is built at a time, so sandboxes that start together wait for one build.
func (c *Cache) Acquire(ctx context.Context, st workspace.Store, v workspace.View, holder string, newer int64) (Base, error) {
	k, key, err := c.keyOf(ctx, st, v)
	if err != nil {
		return Base{}, err
	}
	unlock, err := c.lockKey(ctx, key)
	if err != nil {
		return Base{}, err
	}
	defer unlock()
	if b, ok, err := c.reuse(key, holder, newer); err != nil || ok {
		return b, err
	}
	c.collect(false)
	c.mu.Lock()
	used, size := c.usedBytes(), c.big[key]
	c.mu.Unlock()
	if used >= c.o.MaxBytes || used+size > c.o.MaxBytes {
		return Base{}, ErrFull
	}
	tmp, err := os.MkdirTemp(c.dir, tmpName)
	if err != nil {
		return Base{}, err
	}
	defer func() { _ = removeTree(tmp) }() // nothing is left once it is renamed
	started := time.Now()
	rev, got, err := k.MaterializeKeyed(ctx, v, filepath.Join(tmp, treeName))
	if err != nil {
		return Base{}, fmt.Errorf("sharedbase: building the base: %w", err)
	}
	if got != key {
		return Base{}, fmt.Errorf("sharedbase: building the base: the view changed meanwhile")
	}
	m := meta{Rev: rev, Bytes: treeBytes(filepath.Join(tmp, treeName))}
	raw, err := json.Marshal(m)
	if err != nil {
		return Base{}, err
	}
	if err := atomicfile.Write(filepath.Join(tmp, metaName), raw, 0o600); err != nil {
		return Base{}, err
	}
	if err := os.Mkdir(filepath.Join(tmp, refsName), 0o700); err != nil {
		return Base{}, err
	}
	b, err := func() (Base, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		// Checked here, where one base at a time is published: builds that ran
		// together can not pass the bound between them.
		if c.usedBytes()+m.Bytes > c.o.MaxBytes {
			c.big[key] = m.Bytes
			return Base{}, ErrFull
		}
		if err := os.MkdirAll(filepath.Join(c.dir, key), 0o700); err != nil {
			return Base{}, err
		}
		// The suffix of tmp keeps two bases of one revision apart.
		dir := filepath.Join(c.dir, key, strconv.FormatInt(rev, 10)+"-"+strings.TrimPrefix(filepath.Base(tmp), tmpName))
		if err := os.Rename(tmp, dir); err != nil {
			return Base{}, err
		}
		b := Base{Dir: dir, Tree: filepath.Join(dir, treeName), Rev: m.Rev, Bytes: m.Bytes}
		return b, c.addRef(dir, holder)
	}()
	if err != nil {
		return Base{}, err
	}
	log.Printf("sharedbase: built a base of %d bytes at revision %d in %s", b.Bytes, b.Rev, time.Since(started).Round(time.Millisecond))
	c.collect(false)
	return b, nil
}

// reuse takes the newest base of key above the revision newer.
func (c *Cache) reuse(key, holder string, newer int64) (Base, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var best Base
	found := false
	for _, e := range c.entries(filepath.Join(c.dir, key)) {
		if e.Rev > newer && (!found || e.Rev > best.Rev) {
			best, found = e.Base, true
		}
	}
	if !found {
		return Base{}, false, nil
	}
	if err := c.addRef(best.Dir, holder); err != nil {
		return Base{}, false, err
	}
	return best, true, nil
}

// Release says holder does not use the base in dir any more, and removes what
// that leaves unused. A holder whose folder is removed needs no Release.
func (c *Cache) Release(dir, holder string) {
	if c == nil || dir == "" {
		return
	}
	c.mu.Lock()
	_ = os.Remove(refPath(dir, holder))
	c.mu.Unlock()
	c.collect(false)
}

// Collect removes the bases that nothing uses and that are old, replaced by a
// newer one or over the disk limit. A nil Cache holds none.
func (c *Cache) Collect() {
	if c != nil {
		c.collect(false)
	}
}

type entry struct {
	Base
	key  string
	used time.Time
	refs int
}

// entries lists the complete bases below the folder of a key. It removes the
// references of holders that are gone. The caller holds mu.
func (c *Cache) entries(kdir string) []entry {
	list, _ := os.ReadDir(kdir)
	var out []entry
	for _, d := range list {
		dir := filepath.Join(kdir, d.Name())
		raw, err := os.ReadFile(filepath.Join(dir, metaName)) // #nosec G304 -- a path the add-on builds under its own data folder
		if err != nil {
			continue
		}
		var m meta
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		e := entry{Base: Base{Dir: dir, Tree: filepath.Join(dir, treeName), Rev: m.Rev, Bytes: m.Bytes}, key: filepath.Base(kdir)}
		// The refs folder changes when a reference is added or removed.
		if fi, err := os.Stat(filepath.Join(dir, refsName)); err == nil {
			e.used = fi.ModTime()
		}
		refs, _ := os.ReadDir(filepath.Join(dir, refsName))
		for _, r := range refs {
			p := filepath.Join(dir, refsName, r.Name())
			holder, err := os.ReadFile(p) // #nosec G304 -- a path the add-on builds under its own data folder
			if err == nil {
				_, err = os.Stat(string(holder))
			}
			if errors.Is(err, fs.ErrNotExist) {
				_ = os.Remove(p)
				continue
			}
			e.refs++ // a holder that cannot be checked counts
		}
		out = append(out, e)
	}
	return out
}

func (c *Cache) all() []entry {
	keys, _ := os.ReadDir(c.dir)
	var out []entry
	for _, k := range keys {
		if keyShape.MatchString(k.Name()) {
			out = append(out, c.entries(filepath.Join(c.dir, k.Name()))...)
		}
	}
	return out
}

// usedBytes is the size of the bases that something references. The caller
// holds mu.
func (c *Cache) usedBytes() int64 {
	var n int64
	for _, e := range c.all() {
		if e.refs > 0 {
			n += e.Bytes
		}
	}
	return n
}

// collect removes unused bases. With start it removes every unused one, and
// what was left unfinished.
func (c *Cache) collect(start bool) {
	var trash []string
	c.mu.Lock()
	if start {
		list, _ := os.ReadDir(c.dir)
		for _, d := range list {
			if strings.HasPrefix(d.Name(), tmpName) {
				trash = append(trash, filepath.Join(c.dir, d.Name()))
			}
		}
	}
	all := c.all()
	newest := map[string]int64{}
	var total int64
	for _, e := range all {
		newest[e.key] = max(newest[e.key], e.Rev)
		total += e.Bytes
	}
	now := c.o.Now()
	// The one used longest ago goes first.
	slices.SortFunc(all, func(a, b entry) int { return cmp.Or(a.used.Compare(b.used), cmp.Compare(a.Rev, b.Rev)) })
	for _, e := range all {
		if e.refs > 0 {
			continue
		}
		latest := c.latest[workspace.ViewOfKey(e.key)]
		stale := latest != "" && e.key != latest
		if !start && !stale && e.Rev == newest[e.key] && now.Sub(e.used) < c.o.MaxIdle && total <= c.o.MaxBytes {
			continue
		}
		// Out of the way first, so that no one takes it while it is removed.
		gone, err := os.MkdirTemp(c.dir, tmpName)
		if err != nil {
			break
		}
		trash = append(trash, gone)
		if err := os.Rename(e.Dir, filepath.Join(gone, "base")); err != nil {
			log.Printf("sharedbase: removing a base: %v", err)
			continue
		}
		total -= e.Bytes
		_ = os.Remove(filepath.Dir(e.Dir)) // only when it is empty
	}
	c.mu.Unlock()
	for _, p := range trash {
		if err := removeTree(p); err != nil {
			log.Printf("sharedbase: removing a base: %v", err)
		}
	}
}

// addRef records holder as a user of the base in dir. The caller holds mu.
func (c *Cache) addRef(dir, holder string) error {
	if err := atomicfile.Write(refPath(dir, holder), []byte(holder), 0o600); err != nil {
		return err
	}
	now := c.o.Now()
	return os.Chtimes(filepath.Join(dir, refsName), now, now)
}

func refPath(dir, holder string) string {
	sum := sha256.Sum256([]byte(holder))
	return filepath.Join(dir, refsName, hex.EncodeToString(sum[:16]))
}

// lockKey takes the build lock of a key, or returns the error of ctx.
func (c *Cache) lockKey(ctx context.Context, key string) (func(), error) {
	c.mu.Lock()
	l := c.build[key]
	if l == nil {
		l = make(chan struct{}, 1)
		c.build[key] = l
	}
	c.mu.Unlock()
	select {
	case l <- struct{}{}:
		return func() { <-l }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// treeBytes is the size of the files below dir, rounded to pages.
func treeBytes(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if fi, err := e.Info(); err == nil {
			n += (fi.Size() + 4095) &^ 4095
			if e.IsDir() || fi.Size() == 0 {
				n += 4096
			}
		}
		return nil
	})
	return n
}

// removeTree removes p, also when a folder in it lost its write bit.
func removeTree(p string) error {
	err := os.RemoveAll(p)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	_ = filepath.WalkDir(p, func(q string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			_ = os.Chmod(q, 0o700) // #nosec G302 -- a folder of the add-on's own tree
		}
		return nil
	})
	return os.RemoveAll(p)
}
