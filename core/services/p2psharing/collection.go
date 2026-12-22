package p2psharing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/p2pshare"
)

// CollectionSource is what the collection kind needs of the Files
// collections: the documents of one collection of one account.
type CollectionSource interface {
	// Exists says whether the account has the collection.
	Exists(owner, collection string) bool
	// Entries lists the documents of the collection.
	Entries(owner, collection string) ([]string, error)
	// EntryPath returns the file of a document.
	EntryPath(owner, collection, entry string) (string, error)
}

// CollectionKind shares a Files collection read-only: the peer lists its
// documents and pulls them, as it does a folder, with the same wire and the
// same pull cache. Ref is the name of the collection; Owner is the account.
type CollectionKind struct {
	Src CollectionSource
}

// Kind implements ShareKind.
func (CollectionKind) Kind() Kind { return KindCollection }

// Validate implements ShareKind.
func (k CollectionKind) Validate(_ context.Context, s *Share) error {
	if s.Access == "" {
		s.Access = AccessRead
	}
	if s.Access != AccessRead {
		return invalid("a collection is shared read-only")
	}
	s.Ref = strings.TrimSpace(s.Ref)
	if s.Ref == "" {
		return invalid("a collection is needed")
	}
	if k.Src == nil || !k.Src.Exists(s.Owner, s.Ref) {
		return invalid("the collection does not exist")
	}
	if s.Name == "" {
		s.Name = s.Ref
	}
	return nil
}

// Visible implements ShareKind.
func (k CollectionKind) Visible(_ context.Context, s Share) bool {
	return k.Src != nil && k.Src.Exists(s.Owner, s.Ref)
}

// Describe implements ShareKind.
func (k CollectionKind) Describe(_ context.Context, s Share) Description {
	d := Description{Title: s.Name, Summary: "Read-only collection", Ops: []OpSpec{{Name: "read", Access: AccessRead}}}
	if k.Src != nil {
		if e, err := k.Src.Entries(s.Owner, s.Ref); err == nil {
			d.Meta = map[string]any{"documents": len(e)}
		}
	}
	return d
}

// Serve implements ShareKind.
func (k CollectionKind) Serve(_ context.Context, c *Call) error {
	if k.Src == nil {
		return errors.New("p2psharing: no collections")
	}
	p2pshare.ServeTree(c.Conn, &collectionTree{src: k.Src, owner: c.Share.Owner, coll: c.Share.Ref})
	return nil
}

// Revoke implements ShareKind: a collection holds nothing for the share.
func (CollectionKind) Revoke(context.Context, Share) {}

// collectionTree shows the documents of a collection as one flat folder.
type collectionTree struct {
	src         CollectionSource
	owner, coll string
}

func (t *collectionTree) Close() error { return nil }

func (t *collectionTree) Stat(rel string) (fs.FileInfo, error) {
	if rel == "." {
		return dirInfo{}, nil
	}
	f, err := t.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}

func (t *collectionTree) ReadDir(rel string) ([]fs.DirEntry, error) {
	if rel != "." {
		return nil, fs.ErrNotExist
	}
	names, err := t.src.Entries(t.owner, t.coll)
	if err != nil {
		return nil, err
	}
	var out []fs.DirEntry
	for _, n := range names {
		p, err := t.src.EntryPath(t.owner, t.coll, n)
		if err != nil {
			continue
		}
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		out = append(out, fs.FileInfoToDirEntry(namedInfo{FileInfo: fi, name: n}))
	}
	return out, nil
}

func (t *collectionTree) Open(rel string) (p2pshare.File, error) {
	name := path.Base(rel)
	if rel == "." || name != rel { // a flat folder: no sub-paths
		return nil, fs.ErrNotExist
	}
	names, err := t.src.Entries(t.owner, t.coll)
	if err != nil || !slices.Contains(names, name) {
		return nil, fs.ErrNotExist
	}
	p, err := t.src.EntryPath(t.owner, t.coll, name)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", fs.ErrNotExist, err)
	}
	f, err := os.Open(p) // #nosec G304 -- the path comes from the collection store, for a listed entry
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fs.ErrNotExist
	}
	return namedFile{File: f, name: name}, nil
}

type namedInfo struct {
	fs.FileInfo
	name string
}

func (n namedInfo) Name() string { return n.name }

type namedFile struct {
	*os.File
	name string
}

func (n namedFile) Stat() (fs.FileInfo, error) {
	fi, err := n.File.Stat()
	if err != nil {
		return nil, err
	}
	return namedInfo{FileInfo: fi, name: n.name}, nil
}

var _ io.ReaderAt = namedFile{}

type dirInfo struct{}

func (dirInfo) Name() string       { return "." }
func (dirInfo) Size() int64        { return 0 }
func (dirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (dirInfo) ModTime() time.Time { return time.Time{} }
func (dirInfo) IsDir() bool        { return true }
func (dirInfo) Sys() any           { return nil }
