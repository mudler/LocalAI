package collectors

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// DefaultGracePeriod is how long after its last modification a file stays
// protected. It keeps a file that is still being written, or that a response
// is about to serve, out of every plan.
const DefaultGracePeriod = reclaim.DefaultGracePeriod

// fileLister lists and deletes the regular files of a fixed set of
// directories. The two collectors differ only in the category, the directory
// shape and the file filter, so they share this core.
type fileLister struct {
	category reclaim.Category
	dirs     []string
	// recursive lists the files in subdirectories too.
	recursive bool
	// accept filters by base name. A nil accept takes every file.
	accept func(name string) bool
	// inUse reports a file that is in use right now. It may be nil.
	inUse func(path string) bool
	grace time.Duration
	now   func() time.Time
}

func (l *fileLister) Category() reclaim.Category { return l.category }

// DiskPath returns the first configured directory that exists. When none
// exists yet, it returns the nearest existing parent of the first one, because
// that parent is on the file system the directory will be created on.
func (l *fileLister) DiskPath() string {
	for _, dir := range l.dirs {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	if len(l.dirs) == 0 {
		return ""
	}
	for p := filepath.Clean(l.dirs[0]); ; p = filepath.Dir(p) {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
		if filepath.Dir(p) == p {
			return l.dirs[0]
		}
	}
}

func (l *fileLister) Items(ctx context.Context) ([]reclaim.Item, error) {
	items := []reclaim.Item{}
	seen := map[string]struct{}{}
	cutoff := l.now().Add(-l.grace)
	for _, dir := range l.dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := l.walk(ctx, dir, func(path string, info fs.FileInfo) {
			if _, dup := seen[path]; dup {
				return
			}
			seen[path] = struct{}{}
			var why string
			switch {
			case info.ModTime().After(cutoff):
				why = workerctl.ProtectedRecent
			case l.inUse != nil && l.inUse(path):
				why = workerctl.ProtectedInUse
			}
			items = append(items, reclaim.Item{
				ID:              path,
				Name:            relativeName(dir, path),
				Size:            info.Size(),
				LastUsed:        info.ModTime(),
				Protected:       why != "",
				ProtectedReason: why,
			})
		}); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// nameOf is the path of a file below the configured directory that holds it.
func (l *fileLister) nameOf(path string) string {
	for _, dir := range l.dirs {
		if below(path, filepath.Clean(dir)) {
			return relativeName(dir, path)
		}
	}
	return filepath.Base(path)
}

// relativeName is the path of a file below the directory it was found in.
func relativeName(dir, path string) string {
	if rel, err := filepath.Rel(filepath.Clean(dir), path); err == nil && rel != "." {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(path)
}

// walk calls visit for each regular file below dir. A missing directory is
// empty. Symlinks, to files or to directories, are skipped.
func (l *fileLister) walk(ctx context.Context, dir string, visit func(path string, info fs.FileInfo)) error {
	root := filepath.Clean(dir)
	// The trailing separator makes the walk follow a symlink that is the
	// configured directory itself. That is a configuration choice. Symlinks
	// below it are never followed.
	start := root + string(os.PathSeparator)
	if st, err := os.Stat(start); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("reading %q: %w", dir, err)
	} else if !st.IsDir() {
		return fmt.Errorf("%q is not a directory", dir)
	}
	return filepath.WalkDir(start, func(path string, entry fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if path == start {
				return err
			}
			// An unreadable subdirectory must not hide the other files.
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != start && !l.recursive {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if l.accept != nil && !l.accept(entry.Name()) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		visit(path, info)
		return nil
	})
}

// Delete removes the file the item names. It refuses a path outside the
// configured directories, a symlink, and anything that is not a regular file
// the collector would list. A file that is already gone is not an error.
func (l *fileLister) Delete(ctx context.Context, item reclaim.Item) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := l.resolve(item.ID)
	if err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("checking %q: %w", item.ID, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("refusing to delete %q: not a regular file", item.ID)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// The error text of the system names the full path. The message
		// reaches the API, so give the name below the directory instead.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return fmt.Errorf("deleting %q: %w", l.nameOf(path), err)
	}
	return nil
}

// resolve checks that id is a file the collector may delete and returns the
// path to remove. The check is lexical (no "..", inside a configured
// directory, and for a flat collector directly in it) and physical (the
// parent directory, with its symlinks resolved, stays inside the resolved
// configured directory).
func (l *fileLister) resolve(id string) (string, error) {
	if id == "" || !filepath.IsAbs(id) || strings.ContainsRune(id, 0) {
		return "", fmt.Errorf("refusing to delete %q: not an absolute path", id)
	}
	for _, part := range strings.Split(filepath.ToSlash(id), "/") {
		if part == ".." {
			return "", fmt.Errorf("refusing to delete %q: path traversal", id)
		}
	}
	path := filepath.Clean(id)
	for _, dir := range l.dirs {
		root := filepath.Clean(dir)
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if !l.recursive && strings.ContainsRune(rel, filepath.Separator) {
			continue
		}
		if l.accept != nil && !l.accept(filepath.Base(path)) {
			continue
		}
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return path, nil // nothing there, nothing to remove
			}
			return "", fmt.Errorf("resolving %q: %w", dir, err)
		}
		realParent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return path, nil
			}
			return "", fmt.Errorf("resolving %q: %w", filepath.Dir(id), err)
		}
		r, err := filepath.Rel(realRoot, realParent)
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("refusing to delete %q: outside the directory", id)
		}
		return path, nil
	}
	return "", fmt.Errorf("refusing to delete %q: not in a directory of the %s category", id, l.category)
}
