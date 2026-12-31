// SPDX-License-Identifier: MIT

package replication

import (
	"context"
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

	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/fsperm"
)

// Tree adapts one or more authoritative directories into one recovery point.
// Prefix is a logical restore location, independent of mount points on either
// machine. The root comes from the operator, never a manifest or HTTP request.
type Tree struct {
	Info   Dataset
	Roots  []Root
	Checks []Check
}

type Root struct {
	Dir, Prefix string
	Optional    bool
	Exclude     []string
	Only        []string
	Filter      func(rel string, isDir bool) bool
	// Metadata is always copied, even in inventory or selected mode.
	Metadata  func(string) bool
	Documents bool
	// Only add-on data is probed for SQLite file headers. User uploads and
	// attachment blobs must survive byte for byte even when they are databases.
	Databases       bool
	CoreDB          []string
	DeclaredDB      string
	Opaque          []string
	BoltFile        string
	BackupBolt      func(string) error
	excludeIdentity fs.FileInfo
}

func (t *Tree) roots() []Root    { return t.Roots }
func (t *Tree) Dataset() Dataset { return t.Info }

func inTree(paths []string, name string) bool {
	for _, p := range paths {
		if p == name || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

func (root Root) include(name string, isDir bool) bool {
	if inTree(root.Exclude, name) || (root.Filter != nil && !root.Filter(name, isDir)) {
		return false
	}
	if len(root.Only) == 0 || inTree(root.Only, name) {
		return true
	}
	if isDir {
		for _, p := range root.Only {
			if strings.HasPrefix(p, name+"/") {
				return true
			}
		}
	}
	return false
}

type treeFile struct {
	root int
	rel  string
	info fs.FileInfo
}

// Include the WAL in change detection but never in a recovery point. SQLite
// itself chooses the committed pages to include in the standalone snapshot.
func (t *Tree) scan(ctx context.Context) ([]treeFile, string, error) {
	h := sha256.New()
	var files []treeFile
	for i, r := range t.Roots {
		st, err := os.Lstat(r.Dir)
		if r.Optional && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		if !st.IsDir() || !safeName(r.Prefix) {
			return nil, "", ErrInvalid
		}
		root, err := os.OpenRoot(r.Dir)
		if err != nil {
			return nil, "", err
		}
		err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			if !r.include(rel, d.IsDir()) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if path.Base(rel) == storeMarker {
				return errors.New("a replica directory cannot be nested in a source")
			}
			if !safeName(rel) {
				return fmt.Errorf("non-portable filename in %s", t.Info.ID)
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				return nil
			}
			if r.excludeIdentity != nil && os.SameFile(r.excludeIdentity, info) {
				return nil
			}
			if db, ok := strings.CutSuffix(rel, "-shm"); ok && (slices.Contains(r.CoreDB, db) || (r.probe(db) && sqliteSidecar(root, rel))) {
				return nil
			}
			_, _ = fmt.Fprintf(h, "%d/%s\x00%d %d %d\n", i, rel, info.Size(), info.ModTime().UnixNano(), info.Mode())
			files = append(files, treeFile{i, rel, info})
			return nil
		})
		_ = root.Close()
		if err != nil {
			return nil, "", err
		}
	}
	return files, hex.EncodeToString(h.Sum(nil)), nil
}

func (t *Tree) Revision(ctx context.Context) (string, error) {
	_, hash, err := t.scan(ctx)
	return hash, err
}

func (t *Tree) Capture(ctx context.Context, p Policy, w Writer) error {
	files, _, err := t.scan(ctx)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "localai-snapshot-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := fsperm.Restrict(dir); err != nil {
		return err
	}
	roots := map[int]*os.Root{}
	found := map[string]bool{}
	mark := func(name string) {
		for _, sel := range p.Paths {
			if name == sel || strings.HasPrefix(name, sel+"/") {
				found[sel] = true
			}
		}
	}
	pub, _ := w.(*publisher)
	links := make(map[string]string)
	linkPrefix := assetPrefix(t.Info.ID)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := t.Roots[f.root]
		if roots[f.root] == nil {
			root, err := os.OpenRoot(r.Dir)
			if err != nil {
				return err
			}
			defer func() { _ = root.Close() }()
			roots[f.root] = root
		}
		name := path.Join(r.Prefix, f.rel)
		selected := p.Mode == Selected && inTree(p.Paths, f.rel)
		if f.info.Mode()&os.ModeSymlink != 0 {
			if pub != nil && linkPrefix == r.Prefix+"/" && (p.Mode == Full || selected) {
				to, err := readAlias(roots[f.root], f.rel)
				if err != nil {
					return err
				}
				if to != "" {
					links[name] = path.Join(r.Prefix, to)
					continue
				}
			}
			w.SkipLink()
			continue
		}
		if r.sidecar(roots[f.root], f.rel) {
			continue
		}
		if selected {
			mark(f.rel)
		}
		copyBytes := p.Mode == Full || selected || (r.Metadata != nil && r.Metadata(f.rel))
		if pub != nil && pub.current != nil && pub.reuse(name, f.info, copyBytes) {
			continue
		}
		if err := r.capture(ctx, roots[f.root], f, dir, copyBytes, w); err != nil {
			return err
		}
		if pub != nil && pub.current != nil {
			pub.remember(name, f.info)
		}
	}
	if pub != nil {
		pub.aliases(links, mark)
	}
	if p.Mode == Selected && len(found) != len(p.Paths) {
		return fmt.Errorf("selected files are missing from %s: %w", t.Info.ID, fs.ErrNotExist)
	}
	for _, c := range t.Checks {
		w.Check(c)
	}
	return nil
}

func (r Root) probe(name string) bool {
	if r.DeclaredDB == name {
		return true
	}
	if !r.Databases || inTree(r.Opaque, name) {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".db", ".sqlite", ".sqlite3":
		return true
	}
	return false
}

func (r Root) sidecar(root *os.Root, name string) bool {
	for _, suffix := range []string{"-shm", "-wal", "-journal"} {
		if file, ok := strings.CutSuffix(name, suffix); ok {
			return slices.Contains(r.CoreDB, file) || (r.probe(file) && sqliteSidecar(root, name))
		}
	}
	return false
}

func sqliteSidecar(root *os.Root, name string) bool {
	for _, suffix := range []string{"-shm", "-wal", "-journal"} {
		if file, ok := strings.CutSuffix(name, suffix); ok {
			db, err := root.Open(filepath.FromSlash(file))
			if err != nil {
				return false
			}
			defer func() { _ = db.Close() }()
			return sqliteHeader(db)
		}
	}
	return false
}

func sqliteHeader(f *os.File) bool {
	var b [16]byte
	_, err := f.ReadAt(b[:], 0)
	return err == nil && string(b[:]) == "SQLite format 3\x00"
}

func (r Root) capture(ctx context.Context, root *os.Root, item treeFile, tmp string, copyBytes bool, w Writer) error {
	rel := filepath.FromSlash(item.rel)
	name := path.Join(r.Prefix, item.rel)
	if slices.Contains(r.CoreDB, item.rel) || item.rel == r.BoltFile {
		return r.snapshot(ctx, item, name, tmp, w)
	}
	f, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(st, item.info) || !st.Mode().IsRegular() {
		return errors.New("file replaced during capture")
	}
	if !copyBytes {
		h := sha256.New()
		if _, err := io.Copy(h, contextReader{ctx, f}); err != nil {
			return err
		}
		err = w.Inventory(name, st.Size(), hex.EncodeToString(h.Sum(nil)))
	} else if r.probe(item.rel) && sqliteHeader(f) {
		return r.snapshot(ctx, item, name, tmp, w)
	} else {
		kind := Bytes
		ext := strings.ToLower(path.Ext(name))
		if r.Documents && !inTree(r.Opaque, item.rel) && ext == ".json" {
			kind = JSON
		}
		if r.Prefix == "models" && (ext == ".yaml" || ext == ".yml") {
			kind = Model
		}
		err = w.Add(name, kind, st.Mode(), f)
	}
	if err != nil {
		return err
	}
	after, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if !os.SameFile(st, after) || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return errors.New("file changed during capture")
	}
	return nil
}

func (r Root) snapshot(ctx context.Context, item treeFile, name, tmp string, w Writer) error {
	// SQLite opens paths itself. Reject a substituted directory or swapped
	// file before snapshotting, then verify its identity again afterwards.
	base, err := filepath.EvalSymlinks(r.Dir)
	if err != nil {
		return err
	}
	src := filepath.Join(base, filepath.FromSlash(item.rel))
	for _, file := range dbFiles(item.rel) {
		if err := rejectLinks(r.Dir, file); err != nil {
			return err
		}
	}
	if err := samePath(src, item.info); err != nil {
		return err
	}
	dest := filepath.Join(tmp, "db")
	defer func() { _ = os.Remove(dest) }()
	kind := SQLite
	switch {
	case item.rel == r.BoltFile:
		kind = Bolt
		if r.BackupBolt != nil {
			err = r.BackupBolt(dest)
		} else {
			err = copyBolt(src, dest)
		}
	default:
		// Custom validators expect a standalone file in the primary's
		// scratch directory. The built-in checks run on the receiver.
		if p, ok := w.(*publisher); ok && p.wal != nil && p.scratch == "" {
			streamed, err := p.addWAL(name, src)
			if err != nil {
				return err
			}
			if streamed {
				return samePath(src, item.info)
			}
		}
		if slices.Contains(r.CoreDB, item.rel) {
			err = snapshotCore(ctx, src, dest)
		} else {
			err = recovery.SnapshotSQLite(ctx, src, dest)
		}
	}
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", kind, err)
	}
	db, err := os.Open(dest)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err = w.Add(name, kind, 0600, db); err != nil {
		return err
	}
	return samePath(src, item.info)
}

func samePath(name string, st fs.FileInfo) error {
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return err
	}
	after, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if resolved != filepath.Clean(name) || !os.SameFile(st, after) {
		return errors.New("database moved during capture")
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(b)
}

func validatePolicy(d Dataset, p Policy) error {
	if !slices.Contains(d.Modes, p.Mode) || p.RetentionDays < 0 || p.RetentionDays > 36500 || p.IntervalSeconds < 1 || p.IntervalSeconds > 86400 || len(p.Paths) > 4096 {
		return fmt.Errorf("%s: invalid policy", d.ID)
	}
	if p.Required && (p.Mode == Off || p.Mode == Inventory) {
		return fmt.Errorf("%s: required datasets need a copy", d.ID)
	}
	if p.Mode == Selected && len(p.Paths) == 0 {
		return fmt.Errorf("%s: no selected files", d.ID)
	}
	seen := map[string]bool{}
	for _, name := range p.Paths {
		if !safeName(name) || seen[name] {
			return ErrInvalid
		}
		seen[name] = true
	}
	return nil
}
