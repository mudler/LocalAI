package workspace

import (
	"context"
	"os"

	"golang.org/x/sync/errgroup"
)

// FileLink is one file of a materialized tree: the blob that holds its bytes
// and its path below the root of the tree.
type FileLink struct {
	Blob, Path string
}

// LinkFunc makes path in dir a file with the bytes of blob. It is the LinkTo
// of a blob store, and must be safe to call from several goroutines.
type LinkFunc func(ctx context.Context, blob string, dir *os.Root, path string) error

// materializeWorkers bounds the files of one materialize that are written at
// once. On a network filesystem a cold read costs a round trip of many
// milliseconds, so reads must overlap. Most of the gain is there with 8
// readers; 16 leaves room for a slower store, and more adds load on a store
// that others share.
const materializeWorkers = 16

// LinkFiles writes files below dir, several at a time. The folders of the
// files must exist. After the first error it starts no more files and returns
// that error. It returns only when no file is being written, so the caller can
// remove the tree. A partial tree is left for the caller, also on
// cancellation.
func LinkFiles(ctx context.Context, link LinkFunc, dir *os.Root, files []FileLink) error {
	return linkFiles(ctx, materializeWorkers, link, dir, files)
}

func linkFiles(ctx context.Context, workers int, link LinkFunc, dir *os.Root, files []FileLink) error {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(workers)
	started := 0
	for _, f := range files {
		if gctx.Err() != nil {
			break
		}
		started++
		g.Go(func() error {
			if err := gctx.Err(); err != nil {
				return err
			}
			return link(gctx, f.Blob, dir, f.Path)
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	if started < len(files) {
		return ctx.Err()
	}
	return nil
}
