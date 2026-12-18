package workspace

import (
	"context"
	"errors"
)

// WalkFolders walks the folders from p, breadth first. It lists p, and then
// each folder that enter returned true for, at most limit folders. It calls
// enter for every folder entry of a listed folder, in the order of List, with
// the number of levels from p to the entry (1 for a child of p). A folder that
// a cannot read, or that is missing, counts as listed and has no entries.
// listed counts the folders listed; more is true when limit ended the walk with
// folders left to list.
//
// A store that is a FolderWalker walks by itself. Other stores are listed one
// folder at a time.
func WalkFolders(ctx context.Context, st Store, a Actor, p string, limit int, enter func(dir string, level int) bool) (listed int, more bool, err error) {
	if w, ok := st.(FolderWalker); ok {
		return w.WalkFolders(ctx, a, p, limit, enter)
	}
	type item struct {
		path  string
		level int
	}
	queue := []item{{p, 0}}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if listed >= limit {
			return listed, true, nil
		}
		listed++
		kids, err := st.List(ctx, a, it.path)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return listed, false, err
		}
		for _, k := range kids {
			if k.Kind != KindDir {
				continue
			}
			kp := k.Path
			if kp == "" {
				kp = joinChild(it.path, k.Name)
			}
			if enter(kp, it.level+1) {
				queue = append(queue, item{kp, it.level + 1})
			}
		}
	}
	return listed, false, nil
}
