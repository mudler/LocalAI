// SPDX-License-Identifier: MIT

package replication

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Backends often ship a chain of library names pointing to the same shared
// object. Only reproduce names for regular files already in the same copy.
// Never open a source symlink or let the sender specify a native link target.
func assetPrefix(id string) string {
	switch id {
	case "core.backends":
		return "backends/"
	case "core.models":
		return "models/"
	case "core.packages":
		return "data/addons/packages/"
	}
	return ""
}

func readAlias(root *os.Root, rel string) (string, error) {
	raw, err := root.Readlink(filepath.FromSlash(rel))
	if err != nil {
		return "", err
	}
	to := filepath.ToSlash(raw)
	if path.IsAbs(to) || to == "" || path.Clean(to) != to {
		return "", nil
	}
	name := path.Join(path.Dir(rel), to)
	if !safeName(name) {
		return "", nil
	}
	return name, nil
}

func (p *publisher) aliases(links map[string]string, mark func(string)) {
	if len(links) == 0 {
		return
	}
	files := make(map[string]string)
	for _, f := range p.manifest.Files {
		if f.Kind == Bytes {
			files[f.Path] = f.SHA256
		}
	}
	prefix := assetPrefix(p.manifest.Dataset)
	for name, target := range links {
		// Flatten chains. A cycle or a directory is not a file target.
		for hops := 0; hops < 40 && links[target] != ""; hops++ {
			target = links[target]
		}
		sha, ok := files[target]
		if !ok {
			p.SkipLink()
			continue
		}
		p.manifest.Files = append(p.manifest.Files, File{Path: name, Kind: Link, Target: target, SHA256: sha})
		mark(strings.TrimPrefix(name, prefix))
	}
}

func (m Manifest) validAlias(f File) bool {
	prefix := assetPrefix(m.Dataset)
	if prefix == "" || !strings.HasPrefix(f.Path, prefix) || !strings.HasPrefix(f.Target, prefix) || !safeName(f.Target) ||
		f.Size != 0 || len(f.Chunks) != 0 || f.Executable || m.Mode == Inventory {
		return false
	}
	i, ok := slices.BinarySearchFunc(m.Files, f.Target, func(a File, b string) int { return strings.Compare(a.Path, b) })
	return ok && m.Files[i].Kind == Bytes && m.Files[i].SHA256 == f.SHA256
}

// Recompute the relative spelling from two validated restore paths. On
// Windows a file link works without the symlink creation privilege.
func (m Manifest) restoreAliases(into string) error {
	for _, f := range m.Files {
		if f.Kind != Link {
			continue
		}
		name := filepath.Join(into, filepath.FromSlash(f.Path))
		file := filepath.Join(into, filepath.FromSlash(f.Target))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if runtime.GOOS == "windows" {
			if err := os.Link(file, name); err != nil {
				return err
			}
			continue
		}
		target, err := filepath.Rel(filepath.Dir(name), file)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, name); err != nil {
			return err
		}
	}
	return nil
}
