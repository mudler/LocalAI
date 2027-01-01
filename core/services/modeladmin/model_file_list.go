package modeladmin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/pkg/utils"
)

// Limits of ListModelFiles. The answer goes into the context of a model, so it
// stays small: a models directory can hold thousands of files.
const (
	// DefaultModelFileListLimit is the number of files returned when the
	// request sets no limit.
	DefaultModelFileListLimit = 200
	// MaxModelFileListLimit is the largest limit a request gets.
	MaxModelFileListLimit = 1000

	// partialSuffix marks a download of the shared downloader that is not
	// complete.
	partialSuffix = ".partial"
)

// ModelFileListRequest asks which files the models directory holds.
type ModelFileListRequest struct {
	// Folder limits the answer to one folder, relative to the models
	// directory. Empty means the whole directory.
	Folder string
	// Limit caps the number of files. Zero means DefaultModelFileListLimit;
	// a larger value than MaxModelFileListLimit is reduced to it.
	Limit int
}

// ModelFileEntry is one file of the models directory.
type ModelFileEntry struct {
	// Path is relative to the models directory, slash separated.
	Path  string
	Bytes int64
}

// ModelFileList is the answer of ListModelFiles.
type ModelFileList struct {
	// Folder is the cleaned folder of the request.
	Folder string
	Files  []ModelFileEntry
	// Truncated says that the directory holds more files than Files.
	Truncated bool
}

// ListModelFiles returns the path and size of the files under the models
// directory, in all sub-folders. It confines the folder the way
// InstallModelFile confines its target, and it leaves out hidden entries,
// unfinished downloads and symbolic links that lead out of the models
// directory. A folder that does not exist has no files.
func ListModelFiles(ctx context.Context, modelsPath string, req ModelFileListRequest) (*ModelFileList, error) {
	if modelsPath == "" {
		return nil, errors.New("models path is not configured")
	}
	limit := req.Limit
	switch {
	case limit < 0:
		return nil, invalidModelFile("limit must not be negative")
	case limit == 0:
		limit = DefaultModelFileListLimit
	case limit > MaxModelFileListLimit:
		limit = MaxModelFileListLimit
	}
	out := &ModelFileList{Files: []ModelFileEntry{}}
	if f := strings.TrimRight(req.Folder, `/\`); f != "" && f != "." {
		clean, err := cleanModelRelPath(f)
		if err != nil {
			return nil, err
		}
		out.Folder = clean
	} else if req.Folder != "" && f == "" {
		return nil, invalidModelFile("path must be relative to the models directory, not absolute")
	}

	realBase, err := filepath.EvalSymlinks(modelsPath)
	if err != nil {
		return nil, fmt.Errorf("resolve models path: %w", err)
	}
	root, err := resolveModelFolder(realBase, out.Folder)
	if err != nil || root == "" {
		return out, err
	}

	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			// One unreadable sub-folder must not hide the rest.
			if p != root && d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return walkErr
		}
		if p == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || strings.HasSuffix(d.Name(), partialSuffix) {
			return nil
		}
		size, ok := modelFileSize(p, d, realBase)
		if !ok {
			return nil
		}
		if len(out.Files) == limit {
			out.Truncated = true
			return fs.SkipAll
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out.Files = append(out.Files, ModelFileEntry{Path: path.Join(out.Folder, filepath.ToSlash(rel)), Bytes: size})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list model files: %w", err)
	}
	slices.SortFunc(out.Files, func(a, b ModelFileEntry) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// resolveModelFolder returns the real directory of folder, or "" when it does
// not exist. Each step is resolved and checked, so a symbolic link that leaves
// the models directory is refused before anything behind it is looked at.
func resolveModelFolder(realBase, folder string) (string, error) {
	dir := realBase
	if folder == "" {
		return dir, nil
	}
	for _, seg := range strings.Split(folder, "/") {
		next, err := filepath.EvalSymlinks(filepath.Join(dir, seg))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("resolve folder: %w", err)
		}
		if next != realBase {
			if err := utils.VerifyResolvedPath(next, realBase); err != nil {
				return "", fmt.Errorf("%w: %v", ErrPathNotTrusted, err)
			}
		}
		dir = next
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("check folder: %w", err)
	}
	if !fi.IsDir() {
		return "", invalidModelFile("%s is not a folder", folder)
	}
	return dir, nil
}

// modelFileSize returns the size of a regular file, or of the regular file a
// symbolic link leads to when that file is inside the models directory. The
// walk does not descend into linked folders, so a link cannot make it loop.
func modelFileSize(p string, d fs.DirEntry, realBase string) (int64, bool) {
	if d.Type()&fs.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(p)
		if err != nil || utils.VerifyResolvedPath(target, realBase) != nil {
			return 0, false
		}
		p = target
	}
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return 0, false
	}
	return fi.Size(), true
}
