package gallery

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"
)

// SharedFile is a file that a model declares and that another installed model
// declares too. Deleting the first model keeps it.
type SharedFile struct {
	// Path is the absolute path of the file or of the pack directory.
	Path string
	// Size is the bytes the file or directory holds.
	Size int64
}

// ModelDiskInfo is what one installed model holds on disk.
type ModelDiskInfo struct {
	// Freed is the bytes that deleting the model frees: the files and pack
	// directories that no other installed model uses.
	Freed int64
	// Shared lists what the model declares and another model uses too.
	Shared []SharedFile
	// Err is set when the files of the model could not be listed, for
	// example because its configuration is not valid YAML. Freed and Shared
	// are empty then.
	Err error
}

// installedModelNames lists the names of the models that have a configuration
// file in the models directory.
func installedModelNames(systemState *system.SystemState) ([]string, error) {
	entries, err := os.ReadDir(systemState.Model.ModelsPath)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range entries {
		if f.IsDir() || strings.HasPrefix(f.Name(), "._gallery_") {
			continue
		}
		n, ok := strings.CutSuffix(f.Name(), ".yaml")
		if !ok {
			n, ok = strings.CutSuffix(f.Name(), ".yml")
		}
		if ok && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names, nil
}

// ModelDiskIndex works out, for every installed model and for each name in
// extra, what it holds on disk. It reads each configuration once, so its cost
// grows with the number of models. Calling ModelDiskUsage for every model
// would read every configuration for each of them.
func ModelDiskIndex(systemState *system.SystemState, extra ...string) (map[string]ModelDiskInfo, error) {
	names, err := installedModelNames(systemState)
	if err != nil {
		return nil, err
	}
	for _, n := range extra {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}

	type held struct {
		paths []string // files and pack directories the model removes
		refs  []string // paths the model needs: paths plus what its config names
		err   error
	}
	models := make(map[string]held, len(names))
	owners := map[string]map[string]struct{}{}
	for _, name := range names {
		var h held
		files, refs, err := listModelFilesAndRefs(systemState, name)
		if err != nil {
			h.err = err
		} else {
			packs := strataPackDirs(systemState, name)
			h.paths = append(h.paths, files...)
			h.paths = append(h.paths, packs...)
			h.refs = append(append(h.refs, refs...), packs...)
		}
		models[name] = h
		for _, p := range h.refs {
			if owners[p] == nil {
				owners[p] = map[string]struct{}{}
			}
			owners[p][name] = struct{}{}
		}
	}

	realBase, _ := filepath.EvalSymlinks(systemState.Model.ModelsPath)
	sizes := map[string]int64{}
	sizeOf := func(p string) int64 {
		if n, ok := sizes[p]; ok {
			return n
		}
		// A path that the delete would refuse frees nothing.
		var n int64
		if resolvesInside(realBase, p) {
			n = diskBytes(p)
		}
		sizes[p] = n
		return n
	}

	out := make(map[string]ModelDiskInfo, len(names))
	for name, h := range models {
		st := ModelDiskInfo{Err: h.err}
		for _, p := range h.paths {
			if len(owners[p]) > 1 {
				st.Shared = append(st.Shared, SharedFile{Path: p, Size: sizeOf(p)})
				continue
			}
			st.Freed += sizeOf(p)
		}
		out[name] = st
	}
	return out, nil
}

// diskBytes returns the bytes that deleting p frees. A regular file counts
// its size. A symbolic link counts the size of the link, not of its target:
// removing a link frees only the link. A directory counts the files and the
// links below it, and never follows a link. A path that is missing counts as
// zero.
func diskBytes(p string) int64 {
	info, err := os.Lstat(p)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	var total int64
	_ = filepath.WalkDir(p, func(_ string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		if i, ierr := e.Info(); ierr == nil {
			total += i.Size()
		}
		return nil
	})
	return total
}

// resolvesInside reports whether the parent directory of p, with every
// symbolic link resolved, is realBase or below it. A parent that does not
// exist counts as inside: there is nothing to delete.
func resolvesInside(realBase, p string) bool {
	parent, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return realBase != "" && utils.VerifyResolvedPath(filepath.Join(parent, filepath.Base(p)), realBase) == nil
}

// removeInsideModels removes a file of a model. It refuses a path whose
// parent directory, with its symbolic links resolved, leaves the models
// directory: a link inside the models directory must not lead a delete to
// files outside it. A file that is already gone is not an error.
func removeInsideModels(modelsPath, file string) error {
	realBase, err := filepath.EvalSymlinks(modelsPath)
	if err != nil {
		return fmt.Errorf("resolve the models directory: %w", err)
	}
	if !resolvesInside(realBase, file) {
		return fmt.Errorf("refusing to delete %s: it resolves outside the models directory", file)
	}
	return utils.RemoveIfPresent(file)
}

// ModelDiskUsage returns the bytes that deleting the named model would free:
// the size of the files and the pack directories that DeleteModelFromSystem
// would remove. A file that another installed model also declares is not
// counted, because the delete keeps it. A file that is already missing counts
// as zero. To size many models, use ModelDiskIndex.
func ModelDiskUsage(systemState *system.SystemState, name string) (int64, error) {
	idx, err := ModelDiskIndex(systemState, name)
	if err != nil {
		return 0, err
	}
	st := idx[name]
	if st.Err != nil {
		return 0, st.Err
	}
	return st.Freed, nil
}
