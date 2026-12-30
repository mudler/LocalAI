// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const ConfigurationFormat = "localai.configuration"

// Local sources are rooted by the operator. The same catalog is used by
// a running primary and by the offline snapshot command.
type Local struct {
	Data, Configuration, Content, Models, Backends, Addons string
	Database                                               string
	Uploads, Collections, CollectionDB                     string
	CollectionPostgres, CollectionStandby                  string
	TokenFile                                              string
	BackupPublishers                                       func(string) error
	PostgresStandby                                        string
	Objects                                                ObjectSource
	Extra                                                  []Provider
}

type ObjectSource interface {
	List(context.Context, string) ([]string, error)
	Get(context.Context, string) (io.ReadCloser, error)
}

func dataset(id, name string, required bool, seconds int) Dataset {
	return Dataset{ID: id, Name: name, Format: "tree", Version: 1, Adapter: "files", Modes: []string{Off, Full}, Default: Policy{Mode: Full, Required: required, IntervalSeconds: seconds, RetentionDays: 30}}
}

func (l Local) Providers(ctx context.Context) ([]Provider, error) {
	if l.Data == "" || l.Data == "-" {
		return nil, errors.New("replication needs persistent local data")
	}
	var err error
	if l.Data, err = filepath.Abs(l.Data); err != nil {
		return nil, err
	}
	if filepath.Dir(l.Data) == l.Data {
		return nil, errors.New("cannot replicate a filesystem root")
	}
	for _, dir := range []*string{&l.Configuration, &l.Content, &l.Models, &l.Backends, &l.Addons, &l.Uploads, &l.Collections, &l.CollectionDB} {
		if *dir != "" {
			if *dir, err = filepath.Abs(*dir); err != nil {
				return nil, err
			}
		}
	}
	if l.Collections == "" {
		l.Collections = l.Data
	}
	if l.Addons == "" {
		l.Addons = filepath.Join(l.Data, "addons")
	}
	var out []Provider
	data := Root{Dir: l.Data, Prefix: "data", CoreDB: []string{"database.db", "upgrade_runs.db", "workers.db", "change_log.db"}, Exclude: []string{"addons", "cache", "prompt-cache", "backend-logs", "traces", "replication", "tmp"}}
	data.Exclude = append(data.Exclude, dbFiles("worker_history.db")...)
	extra := []string{l.Configuration, l.Content, l.Models, l.Backends, l.Addons, l.Uploads}
	if l.Collections != l.Data {
		extra = append(extra, l.Collections)
	}
	if l.CollectionDB != "" && l.CollectionDB != filepath.Join(l.Collections, "collections") {
		// A custom vector directory may live under the collection owner's
		// root. Both belong to one dataset. No other overlaps are allowed.
		rel, err := filepath.Rel(l.Collections, l.CollectionDB)
		if l.Collections == l.Data || err != nil || !filepath.IsLocal(rel) || rel == "." {
			extra = append(extra, l.CollectionDB)
		}
	}
	for i, d := range extra {
		if d != "" {
			if err := validateRoot(l.Data, d, extra[:i]); err != nil {
				return nil, err
			}
			rel, err := filepath.Rel(l.Data, d)
			if err == nil && filepath.IsLocal(rel) {
				if rel == "." {
					return nil, errors.New("replication requires distinct data and asset directories")
				}
				data.Exclude = append(data.Exclude, filepath.ToSlash(rel))
			}
		}
	}
	if l.Collections == l.Data {
		data.Filter = func(rel string, isDir bool) bool { return !collectionPath(rel, false) }
	}
	out = append(out, l.collectionProvider())
	if l.CollectionPostgres != "" && l.CollectionPostgres != l.Database {
		out = append(out, &Postgres{URL: l.CollectionPostgres, Standby: l.CollectionStandby, Collections: true})
	}
	info := dataset("core.state", "Accounts, chats, files and credentials", true, 30)
	info.Adapter = "sqlite+files"
	state := &Tree{Info: info, Roots: []Root{data}}
	db := "data/database.db"
	if strings.HasPrefix(l.Database, "postgres://") || strings.HasPrefix(l.Database, "postgresql://") {
		out = append(out, &Postgres{URL: l.Database, Standby: l.PostgresStandby})
		db = ""
		state.Info.Adapter = "files"
	} else if l.Database != "" {
		l.Database, err = sqlitePath(l.Database)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(l.Data, l.Database)
		if err != nil || !filepath.IsLocal(rel) || inTree(data.Exclude, filepath.ToSlash(rel)) {
			// Normalize an external auth DB under data in the restore tree.
			state.Roots = append(state.Roots, Root{Dir: filepath.Dir(l.Database), Only: dbFiles(filepath.Base(l.Database)), Prefix: "database", CoreDB: []string{filepath.Base(l.Database)}})
			db = path.Join("database", filepath.Base(l.Database))
		} else {
			db = path.Join("data", filepath.ToSlash(rel))
			state.Roots[0].CoreDB = append(data.CoreDB, filepath.ToSlash(rel))
		}
	} else if _, err := os.Stat(filepath.Join(l.Data, "database.db")); errors.Is(err, fs.ErrNotExist) {
		db = ""
	}
	if db != "" {
		state.Checks = []Check{{Database: db, Table: "studio_ws_nodes", Column: "blob", Directory: "data/chats/blobs", Layout: "sha256", Optional: true}}
	}
	if l.Objects != nil {
		state.Roots[0].Exclude = append(data.Exclude, "chats/blobs")
		out = append(out, &objectTree{state, l.Objects})
	} else {
		out = append(out, state)
	}
	if l.Configuration != "" {
		info := dataset("core.configuration", "Configuration and branding", true, 30)
		info.Format = ConfigurationFormat
		out = append(out, &Tree{Info: info, Roots: []Root{{Dir: l.Configuration, Prefix: "configuration", Documents: true}}})
	}
	if l.Uploads != "" {
		out = append(out, &Tree{Info: dataset("core.uploads", "Uploaded files", true, 60), Roots: []Root{{Dir: l.Uploads, Prefix: "uploads"}}})
	}
	if l.Content != "" {
		out = append(out, &Tree{Info: dataset("core.content", "Generated content", false, 300), Roots: []Root{{Dir: l.Content, Prefix: "content"}}})
	}
	for _, id := range []string{"backend-logs", "traces", "telemetry"} {
		d := dataset("core."+id, id, false, 300)
		d.Default.Mode = Off
		d.Default.RetentionDays = 7
		root := Root{Dir: l.Data, Prefix: "data", Only: []string{id}}
		if id == "telemetry" {
			root.CoreDB = []string{"worker_history.db"}
			root.Only = dbFiles("worker_history.db")
		}
		out = append(out, &Tree{Info: d, Roots: []Root{root}})
	}
	if l.Models != "" {
		out = append(out, assets("core.models", "Models and configurations", l.Models, "models", modelMetadata))
	}
	if l.Backends != "" {
		out = append(out, assets("core.backends", "Backends", l.Backends, "backends", nil))
	}
	addons, err := addonProviders(ctx, l.Addons, l.BackupPublishers)
	if err != nil {
		return nil, err
	}
	out = append(out, addons...)
	if l.TokenFile != "" {
		identity, err := os.Stat(l.TokenFile)
		if err != nil {
			return nil, err
		}
		token, err := filepath.Abs(l.TokenFile)
		if err != nil {
			return nil, err
		}
		for _, p := range out {
			if tree, ok := p.(interface{ roots() []Root }); ok {
				roots := tree.roots()
				for i := range roots {
					// Skip both hard links and the configured path. The
					// latter still matters if a rotation replaces the inode.
					roots[i].excludeIdentity = identity
					rel, err := filepath.Rel(roots[i].Dir, token)
					if err == nil && filepath.IsLocal(rel) {
						roots[i].Exclude = append(roots[i].Exclude, filepath.ToSlash(rel))
					}
				}
			}
		}
	}
	return append(out, l.Extra...), nil
}

func validateRoot(data, dir string, earlier []string) error {
	if filepath.Dir(dir) == dir {
		return errors.New("cannot replicate a filesystem root")
	}
	under := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && filepath.IsLocal(rel)
	}
	if under(dir, data) || under(filepath.Join(data, "replication"), dir) {
		return errors.New("a replication source overlaps LocalAI state")
	}
	for _, other := range earlier {
		if other != "" && (under(dir, other) || under(other, dir)) {
			return errors.New("replication requires distinct source directories")
		}
	}
	return nil
}

// Keep only the collection subtrees in a shared directory: a user's other
// private data must not follow the collections retention policy.
func collectionPath(rel string, isDir bool) bool {
	parts := strings.SplitN(rel, "/", 4)
	if parts[0] == "users" {
		if len(parts) < 3 {
			return isDir
		}
		parts = parts[2:]
	}
	return parts[0] == "assets" || parts[0] == "collections"
}

func (l Local) collectionProvider() Provider {
	info := dataset("core.collections", "Collections and source files", true, 60)
	root := Root{Dir: l.Collections, Prefix: "collections-state", Filter: collectionPath}
	if l.Collections == l.Data {
		root.Prefix = "data"
	}
	tree := &Tree{Info: info, Roots: []Root{root}}
	if l.CollectionDB != "" && l.CollectionDB != filepath.Join(l.Collections, "collections") {
		tree.Roots[0].Exclude = []string{"collections"}
		if rel, err := filepath.Rel(l.Collections, l.CollectionDB); err == nil && filepath.IsLocal(rel) {
			tree.Roots[0].Exclude = append(tree.Roots[0].Exclude, filepath.ToSlash(rel))
		}
		tree.Roots = append(tree.Roots, Root{Dir: l.CollectionDB, Prefix: "collections-db"})
	}
	return tree
}

func dbFiles(path string) []string {
	return []string{path, path + "-shm", path + "-wal", path + "-journal"}
}

func modelMetadata(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".yaml", ".yml", ".json", ".tmpl", ".jinja", ".jinja2", ".txt":
		return true
	}
	return false
}

func assets(id, name, dir, prefix string, metadata func(string) bool) *assetTree {
	d := dataset(id, name, false, 3600)
	d.Modes = []string{Off, Inventory, Selected, Full}
	d.Default.Mode = Inventory
	return &assetTree{&Tree{Info: d, Roots: []Root{{Dir: dir, Prefix: prefix, Metadata: metadata}}}}
}

type objectTree struct {
	*Tree
	objects ObjectSource
}

const workspacePrefix = "workspace/blobs/"

// A deletion at the object store may not change the local database. Include
// membership in the revision, without downloading the objects on every poll.
func (s *objectTree) Revision(ctx context.Context) (string, error) {
	local, err := s.Tree.Revision(ctx)
	if err != nil {
		return "", err
	}
	keys, err := s.objects.List(ctx, workspacePrefix)
	if err != nil {
		return "", err
	}
	slices.Sort(keys)
	h := sha256.New()
	_, _ = io.WriteString(h, local)
	for _, key := range keys {
		_, _ = io.WriteString(h, "\x00"+key)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *objectTree) Capture(ctx context.Context, p Policy, w Writer) error {
	if err := s.Tree.Capture(ctx, p, w); err != nil {
		return err
	}
	keys, err := s.objects.List(ctx, workspacePrefix)
	if err != nil {
		return err
	}
	pub, _ := w.(*publisher)
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		sha, ok := strings.CutPrefix(key, workspacePrefix)
		if !ok || !validHash.MatchString(sha) {
			return ErrInvalid
		}
		name := path.Join("data/chats/blobs", sha[:2], sha[2:4], sha)
		if pub != nil && pub.current != nil && pub.reuseObject(name, sha) {
			continue
		}
		r, err := s.objects.Get(ctx, key)
		if err != nil {
			return err
		}
		h := sha256.New()
		err = w.Add(name, Bytes, 0600, io.TeeReader(r, h))
		_ = r.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != sha {
			return ErrCorrupt
		}
		if pub != nil && pub.current != nil {
			pub.remember(name, nil)
		}
	}
	return nil
}

// Read only the active receipt from the owner's atomically published journal.
// Package-supplied directory names are never used as host roots.
type journalView struct {
	Addons map[string]struct {
		Installed   bool
		Generation  uint64
		Generations []struct {
			Number  uint64
			Receipt struct{ Manifest contract.Manifest }
		}
	}
}

func addonProviders(ctx context.Context, dir string, backup func(string) error) ([]Provider, error) {
	if err := rejectLinks(dir, "journal.json"); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var j journalView
	raw, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// The owner can trust publishers and save settings before the
		// first install. Never infer an empty owner over existing data.
		for _, sub := range []string{"data", "packages"} {
			children, err := readChildren(dir, sub)
			if err != nil {
				return nil, err
			}
			if len(children) != 0 {
				return nil, errors.New("missing add-on journal for existing installation")
			}
		}
	case err != nil:
		return nil, err
	case json.Unmarshal(raw, &j) != nil || j.Addons == nil:
		return nil, errors.New("invalid add-on journal")
	}
	d := dataset("core.addons", "Add-on ownership, grants and registry", true, 60)
	root := Root{
		Dir: dir, Prefix: "data/addons", BoltFile: "trusted-publishers.db", BackupBolt: backup,
		Filter:  func(rel string, _ bool) bool { return !strings.HasPrefix(rel, ".journal-") },
		Exclude: []string{"data", "cache", "backups", "tmp", "uploads", "recovery", "artifacts", "packages", "runtime", "owner.lock", "loopback-port"},
	}
	out := []Provider{&ownerTree{&Tree{Info: d, Roots: []Root{root}}, digest(raw)}}
	if st, err := os.Lstat(filepath.Join(dir, "packages")); err == nil && st.IsDir() {
		p := assets("core.packages", "Add-on packages", filepath.Join(dir, "packages"), "data/addons/packages", nil)
		p.Info.Default.Mode = Full
		out = append(out, p)
	}
	for id, st := range j.Addons {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !st.Installed {
			continue
		}
		idx := slices.IndexFunc(st.Generations, func(g struct {
			Number  uint64
			Receipt struct{ Manifest contract.Manifest }
		}) bool {
			return g.Number == st.Generation
		})
		if idx < 0 || !contract.ValidAddonID(id) {
			return nil, errors.New("invalid installed add-on")
		}
		m := st.Generations[idx].Receipt.Manifest
		if m.ID != id {
			return nil, ErrInvalid
		}
		providers, err := addonDatasets(dir, m)
		if err != nil {
			return nil, err
		}
		out = append(out, providers...)
	}
	return out, nil
}

// A new installation or upgrade can change the declarations between
// discovery and capture. Wait for rediscovery instead of publishing the
// new owner journal with the old partition of add-on data.
type ownerTree struct {
	*Tree
	journal string
}

func (t *ownerTree) Capture(ctx context.Context, p Policy, w Writer) error {
	if err := t.Tree.Capture(ctx, p, w); err != nil {
		return err
	}
	dir := t.Roots[0].Dir
	if err := rejectLinks(dir, "journal.json"); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if digest(raw) != t.journal {
		return errors.New("add-on journal changed since discovery")
	}
	return nil
}

func addonDatasets(dir string, m contract.Manifest) ([]Provider, error) {
	id := "addons." + m.ID
	prefix := path.Join("data/addons/data", m.ID)
	if !contract.ValidAddonID(m.ID) {
		return nil, ErrInvalid
	}
	if err := rejectLinks(dir, path.Join("data", m.ID)); err != nil {
		return nil, err
	}
	base := filepath.Join(dir, "data", m.ID)
	d := dataset(id, m.ID, true, 30)
	d.Adapter = "sqlite+files"
	d.Format = "addon." + m.ID
	d.Version = max(1, m.DataFormat.Max)
	d.Dependencies = []string{"core.addons"}
	root := Root{Dir: base, Prefix: prefix, Optional: true, Databases: true, Exclude: append([]string{"tmp", "exports"}, m.Data.CachePaths()...)}
	var out []Provider
	if m.Data != nil {
		if err := m.Data.ValidateReplication(); err != nil {
			return nil, err
		}
		for _, g := range m.Data.Replication {
			if err := rejectLinks(base, g.Path); err != nil {
				return nil, err
			}
			root.Exclude = append(root.Exclude, g.Path)
			for _, blob := range g.Blobs {
				if err := rejectLinks(base, blob); err != nil {
					return nil, err
				}
				root.Exclude = append(root.Exclude, blob)
			}
			children := []string{""}
			if g.Each {
				children = nil
				entries, err := readChildren(base, g.Path)
				if err != nil {
					return nil, err
				}
				for _, child := range entries {
					if child.Type()&fs.ModeSymlink != 0 {
						return nil, ErrInvalid
					}
					if !child.IsDir() || strings.HasPrefix(child.Name(), ".") {
						continue
					}
					if !contract.ValidName(child.Name()) {
						return nil, fmt.Errorf("invalid group in %s", id)
					}
					children = append(children, child.Name())
				}
			}
			for _, child := range children {
				sub := path.Join(g.Path, child)
				subID := id + "." + g.ID
				if child != "" {
					subID += "." + child
				}
				info := dataset(subID, subID, !g.Optional, 30)
				info.Format = d.Format + "." + g.ID
				info.Version = d.Version
				info.Dependencies = []string{id}
				if g.Optional {
					info.Default.Mode = Off
				}
				group := Root{Dir: base, Prefix: prefix, Only: append([]string{sub}, g.Blobs...), Exclude: m.Data.CachePaths(), Opaque: slices.Clone(g.Blobs), Optional: !g.Each, Documents: g.JSON, Databases: true}
				t := &Tree{Info: info, Roots: []Root{group}}
				if a := g.Attachments; a != nil {
					t.Info.Adapter = "sqlite+files"
					t.Roots[0].Opaque = append(t.Roots[0].Opaque, path.Join(sub, a.Directory))
					t.Roots[0].DeclaredDB = path.Join(sub, a.Database)
					t.Checks = []Check{{Database: path.Join(prefix, sub, a.Database), Table: a.Table, Column: a.Filename, Digest: a.SHA256, Directory: path.Join(prefix, sub, a.Directory), Layout: "flat"}}
				}
				out = append(out, t)
			}
		}
	}
	return append([]Provider{&Tree{Info: d, Roots: []Root{root}}}, out...), nil
}

// A package can declare only relative paths. Reject links at every step
// before using any component as a new root, even if it resolves in-tree.
func rejectLinks(base, rel string) error {
	if !safeName(rel) {
		return ErrInvalid
	}
	name := base
	for _, part := range append([]string{""}, strings.Split(rel, "/")...) {
		name = filepath.Join(name, part)
		st, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return ErrInvalid
		}
	}
	return nil
}

func readChildren(base, rel string) ([]fs.DirEntry, error) {
	root, err := os.OpenRoot(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}
