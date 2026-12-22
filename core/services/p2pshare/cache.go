package p2pshare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"
)

// Mount is a remote share that this instance pulled into its Files view.
type Mount struct {
	Peer  string `json:"peer"`
	Share string `json:"share"`
	Name  string `json:"name"`
	// Kind is the kind of the share on the owner: folder or collection.
	Kind      string    `json:"kind,omitempty"`
	MountedAt time.Time `json:"mounted_at"`
}

// Ref is the name of the mount in the remote= parameter: peer:share.
func (m Mount) Ref() string { return m.Peer + ":" + m.Share }

var safeID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

func validID(s string) bool { return safeID.MatchString(s) && s != "." && s != ".." }

// Cache keeps what a client pulled, and the mounts. Names in the cache are
// hashes of the remote paths: a path of the owner never names a local path.
type Cache struct {
	dir string
	mu  sync.Mutex
}

// NewCache returns a cache in dir.
func NewCache(dir string) *Cache { return &Cache{dir: dir} }

func (c *Cache) shareDir(peer, share string) (string, error) {
	if !validID(peer) || !validID(share) {
		return "", fmt.Errorf("%w: bad peer or share ID", ErrInvalid)
	}
	return filepath.Join(c.dir, "shares", peer, share), nil
}

func key(p string) string {
	h := sha256.Sum256([]byte(cleanRel(p)))
	return hex.EncodeToString(h[:])
}

// Purge forgets everything cached of a share.
func (c *Cache) Purge(peer, share string) error {
	d, err := c.shareDir(peer, share)
	if err != nil {
		return err
	}
	return os.RemoveAll(d)
}

type listingFile struct {
	Entries   []Entry   `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
	At        time.Time `json:"at"`
}

func (c *Cache) putListing(peer, share, p string, l listingFile) error {
	d, err := c.shareDir(peer, share)
	if err != nil {
		return err
	}
	d = filepath.Join(d, "list")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(l)
	return os.WriteFile(filepath.Join(d, key(p)+".json"), raw, 0o600)
}

func (c *Cache) getListing(peer, share, p string) (listingFile, bool) {
	d, err := c.shareDir(peer, share)
	if err != nil {
		return listingFile{}, false
	}
	raw, err := os.ReadFile(filepath.Join(d, "list", key(p)+".json"))
	var l listingFile
	if err != nil || json.Unmarshal(raw, &l) != nil {
		return listingFile{}, false
	}
	return l, true
}

type blobMeta struct {
	ETag string `json:"etag"`
	Size int64  `json:"size"`
}

// blob returns the paths of the content, the partial content and the
// metadata of a cached file.
func (c *Cache) blob(peer, share, p string) (data, part, meta string, err error) {
	d, err := c.shareDir(peer, share)
	if err != nil {
		return "", "", "", err
	}
	d = filepath.Join(d, "blob")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", "", "", err
	}
	k := key(p)
	return filepath.Join(d, k), filepath.Join(d, k+".part"), filepath.Join(d, k+".json"), nil
}

func readMeta(p string) (blobMeta, bool) {
	raw, err := os.ReadFile(p)
	var m blobMeta
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return blobMeta{}, false
	}
	return m, true
}

func writeMeta(p string, m blobMeta) error {
	raw, _ := json.Marshal(m)
	return os.WriteFile(p, raw, 0o600)
}

// Cached returns the path of a fully cached file and what is known of it.
func (c *Cache) Cached(peer, share, p string) (string, Entry, bool) {
	data, _, meta, err := c.blob(peer, share, p)
	if err != nil {
		return "", Entry{}, false
	}
	m, ok := readMeta(meta)
	fi, err := os.Stat(data)
	if !ok || err != nil || fi.Size() != m.Size {
		return "", Entry{}, false
	}
	return data, Entry{Name: filepath.Base(cleanRel(p)), Kind: "file", Size: m.Size, ETag: m.ETag, Modified: fi.ModTime().UTC()}, true
}

// Mounts lists the mounts.
func (c *Cache) Mounts() []Mount {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loadMounts()
}

func (c *Cache) loadMounts() []Mount {
	raw, err := os.ReadFile(filepath.Join(c.dir, "mounts.json"))
	var out []Mount
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func (c *Cache) saveMounts(ms []Mount) error {
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(ms, "", "  ")
	tmp := filepath.Join(c.dir, "mounts.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.dir, "mounts.json"))
}

// Mount adds a mount; mounting again changes nothing.
func (c *Cache) Mount(m Mount) (Mount, error) {
	if !validID(m.Peer) || !validID(m.Share) {
		return Mount{}, fmt.Errorf("%w: bad peer or share ID", ErrInvalid)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ms := c.loadMounts()
	for _, o := range ms {
		if o.Ref() == m.Ref() {
			return o, nil
		}
	}
	if m.MountedAt.IsZero() {
		m.MountedAt = time.Now().UTC()
	}
	return m, c.saveMounts(append(ms, m))
}

// Mounted returns the mount of a ref.
func (c *Cache) Mounted(ref string) (Mount, bool) {
	for _, m := range c.Mounts() {
		if m.Ref() == ref {
			return m, true
		}
	}
	return Mount{}, false
}

// Unmount removes a mount and its cache.
func (c *Cache) Unmount(peer, share string) error {
	c.mu.Lock()
	ms := c.loadMounts()
	i := slices.IndexFunc(ms, func(m Mount) bool { return m.Peer == peer && m.Share == share })
	if i >= 0 {
		if err := c.saveMounts(slices.Delete(ms, i, i+1)); err != nil {
			c.mu.Unlock()
			return err
		}
	}
	c.mu.Unlock()
	if i < 0 {
		return ErrNotFound
	}
	return c.Purge(peer, share)
}
