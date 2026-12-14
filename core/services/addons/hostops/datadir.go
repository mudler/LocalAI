// SPDX-License-Identifier: MIT
package hostops

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The files that an operation reads or writes on disk are in the data directory
// of the add-on that calls. These functions are the only way there.

// dataRoot opens the data directory of an add-on. Every file operation of the
// add-on goes through the result: an os.Root never follows a link out of its
// folder, even when the add-on, which owns the folder, swaps a folder for a
// link while the operation runs.
func dataRoot(dataDirOf func(string) string, addonID string) (*os.Root, error) {
	dir := dataDirOf(addonID)
	if dir == "" {
		return nil, fmt.Errorf("%w: no data directory", ErrBadRequest)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: no data directory", ErrBadRequest)
	}
	return r, nil
}

// dataFolder opens the folder rel inside the data directory of the add-on. It
// refuses an absolute path, a path that names a parent, and any symbolic link
// on the way. The folders are created when create is set. The caller closes
// the result. The result stays bound to the folder it opened, so a later swap
// of one of the folders above it cannot redirect what the caller does.
func dataFolder(dataDirOf func(string) string, addonID, rel string, create bool) (*os.Root, error) {
	bad := fmt.Errorf("%w: dir must be a relative folder inside the add-on data directory", ErrBadRequest)
	if rel == "" || strings.ContainsRune(rel, 0) || filepath.IsAbs(rel) || strings.Contains(rel, "\\") {
		return nil, bad
	}
	root, err := dataRoot(dataDirOf, addonID)
	if err != nil {
		return nil, bad
	}
	defer func() { _ = root.Close() }()
	cur := ""
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return nil, bad
		}
		cur = path.Join(cur, seg)
		fi, err := root.Lstat(cur)
		switch {
		case err == nil:
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return nil, bad
			}
		case errors.Is(err, os.ErrNotExist) && create:
			if err := root.Mkdir(cur, 0o700); err != nil {
				return nil, err
			}
		default:
			return nil, bad
		}
	}
	dir, err := root.OpenRoot(rel)
	if err != nil {
		return nil, bad
	}
	return dir, nil
}

// dataFileIn opens the folder that holds the file rel inside the data directory
// of the add-on, and returns it with the name of the file. The folders above
// the file are created when create is set; the file itself must not be a
// link. The caller closes the folder.
func dataFileIn(dataDirOf func(string) string, addonID, rel string, create bool) (*os.Root, string, error) {
	dir, name := filepath.Split(rel)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "\\\x00") {
		return nil, "", fmt.Errorf("%w: the file must be a relative file inside the add-on data directory", ErrBadRequest)
	}
	var base *os.Root
	var err error
	if dir != "" {
		base, err = dataFolder(dataDirOf, addonID, strings.TrimSuffix(dir, "/"), create)
	} else {
		base, err = dataRoot(dataDirOf, addonID)
	}
	if err != nil {
		return nil, "", err
	}
	if fi, err := base.Lstat(name); err == nil && !fi.Mode().IsRegular() {
		_ = base.Close()
		return nil, "", fmt.Errorf("%w: the file must be a regular file", ErrBadRequest)
	}
	return base, name, nil
}

func (h *WorkspaceHost) dataDir(addonID, rel string, create bool) (*os.Root, error) {
	return dataFolder(h.DataDir, addonID, rel, create)
}

func (h *WorkspaceHost) dataFile(addonID, rel string, create bool) (*os.Root, string, error) {
	return dataFileIn(h.DataDir, addonID, rel, create)
}
