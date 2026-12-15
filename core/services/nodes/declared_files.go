package nodes

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/xlog"
)

// declaredExtraFiles returns the files the model's install declared that the
// path fields of opts do not already stage: neither named by a field nor
// inside a directory a field names. It must run on the local paths, before
// staging rewrites the fields to remote ones.
func (r *SmartRouter) declaredExtraFiles(trackingKey string, opts *pb.ModelOptions) []string {
	if r.modelFiles == nil || opts == nil || trackingKey == "" {
		return nil
	}
	covered := append([]string{
		opts.ModelFile, opts.MMProj, opts.LoraAdapter, opts.DraftModel,
		opts.CLIPModel, opts.Tokenizer, opts.AudioPath, opts.LoraBase,
	}, opts.LoraAdapters...)

	seen := map[string]struct{}{}
	var extra []string
	for _, p := range r.modelFiles(trackingKey) {
		p = filepath.Clean(p)
		if _, dup := seen[p]; dup || coveredByField(p, covered) {
			continue
		}
		seen[p] = struct{}{}
		extra = append(extra, p)
	}
	return extra
}

func coveredByField(path string, fields []string) bool {
	for _, f := range fields {
		if f == "" {
			continue
		}
		f = filepath.Clean(f)
		if path == f || strings.HasPrefix(path, f+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// existingFiles drops declared files that are not on the frontend. An install
// can declare files that are gone by load time (an archive unpacked and then
// removed, say), so a missing one is not a reason to refuse the load; the
// backend reports it if it really needed it.
func existingFiles(paths []string, nodeName, trackingKey string) []string {
	out := paths[:0:0]
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			xlog.Warn("Skipping staging for declared model file that is not on the frontend", "path", p, "node", nodeName, "model", trackingKey, "error", err)
			continue
		}
		out = append(out, p)
	}
	return out
}

// stagingPayloadBytes totals the on-disk size of everything staging uploads
// for a model. The first shard of a split GGUF can be a few MB of metadata
// while the weights sit in the others, so sizing less than the whole list
// starves the load budget, the disk-headroom check and the admission of the
// worker. A path that is not on the frontend counts nothing: a backend handed
// a bare HuggingFace repo id fetches its own weights on the worker, and there
// is no way to size that from here.
func (r *SmartRouter) stagingPayloadBytes(trackingKey string, opts *pb.ModelOptions) int64 {
	return r.planStaging(trackingKey, opts).bytes()
}

// diskHeadroomSizeTimeout bounds how long scheduling waits for one node to
// report the files it holds. A file it has not reported by then counts in full,
// as it did before nodes were asked at all.
const diskHeadroomSizeTimeout = 5 * time.Second

// stagedDiskRequirement returns, for each node, the free bytes it needs when
// the files it already holds are counted: for every file, what its local size
// exceeds the size of the file the node holds under the same key, plus the
// margin (diskRequirementForMissing). An upload replaces the file under its
// key, so a stale or partial copy gives its space back as it is overwritten;
// sizes are enough, no hashing is needed. A file whose size the node does not
// report counts in full. ok is false when there is nothing to size or the
// stager cannot report sizes at all.
func (r *SmartRouter) stagedDiskRequirement(ctx context.Context, trackingKey string, opts *pb.ModelOptions) (required func(BackendNode) uint64, ok bool) {
	sizer, isSizer := r.fileStager.(RemoteFileSizer)
	if !isSizer {
		return nil, false
	}
	files := r.planStaging(trackingKey, opts).sizedFiles(trackingKey)
	if len(files) == 0 {
		return nil, false
	}
	// Largest first, so a node that cannot store what it is missing anyway is
	// asked no further.
	slices.SortFunc(files, func(a, b sizedFile) int { return cmp.Compare(b.size, a.size) })
	unsupported := false
	return func(n BackendNode) uint64 {
		sizeCtx, cancel := context.WithTimeout(ctx, diskHeadroomSizeTimeout)
		defer cancel()
		var missing int64
		asked := 0
		for _, f := range files {
			var held int64
			if !unsupported && sizeCtx.Err() == nil && uint64(missing) <= n.AvailableDisk {
				asked++
				size, err := sizer.RemoteFileSize(sizeCtx, n.ID, f.key)
				switch {
				case errors.Is(err, errors.ErrUnsupported):
					// The route cannot report sizes (S3 staging): no node can.
					unsupported = true
				case err != nil:
					xlog.Debug("Could not read the size of a staged file on the node; counting it in full", "node", n.Name, "key", f.key, "error", err)
				default:
					held = size
				}
			}
			if held < f.size {
				missing += f.size - held
			}
		}
		if asked < len(files) {
			xlog.Debug("Stopped asking the node for the files it holds; the rest count in full", "node", n.Name, "asked", asked, "files", len(files), "error", sizeCtx.Err())
		}
		return diskRequirementForMissing(missing)
	}, true
}
