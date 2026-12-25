package diskreclaim

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// treeInfo is the size of a path and the newest modification time inside it.
// An entry that cannot be read counts as modified now, so a tree that cannot
// be inspected is never judged old, and its size is a lower bound.
func treeInfo(root string, now time.Time) (size int64, newest time.Time) {
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			newest = now
			return nil
		}
		info, err := d.Info()
		if err != nil {
			newest = now
			return nil
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		if info.Mode().IsRegular() {
			size += info.Size()
		}
		return nil
	})
	return size, newest
}

// within reports whether path is strictly below root, by name. It does not
// follow links.
func within(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// removeBelow deletes path, a file or a directory tree, after checking that
// it lies below root and is not a link. A path that is gone is not an error.
func removeBelow(root, path string) error {
	if !within(root, path) {
		return fmt.Errorf("refusing to delete a path outside %q", filepath.Base(root))
	}
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to delete a link")
	}
	// The parent may itself be a link that leaves the root.
	if real, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		if rootReal, err := filepath.EvalSymlinks(root); err == nil && real != rootReal && !within(rootReal, real) {
			return fmt.Errorf("refusing to delete a path that leaves %q through a link", filepath.Base(root))
		}
	}
	return os.RemoveAll(path)
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.Base(path)
	}
	return r
}
