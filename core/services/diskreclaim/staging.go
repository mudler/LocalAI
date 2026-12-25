package diskreclaim

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/downloader"
)

// StagingIdle is how long a staging item must be untouched before it is
// taken for abandoned. A running download writes all the time, and the
// download stall guard aborts a silent one, so an hour of silence is a
// leftover of a crash.
const StagingIdle = time.Hour

// ociStagingPrefix names the working directory of one OCI image download in
// the staging directory (pkg/oci).
const ociStagingPrefix = "localai-oci-"

// partialTreesDir is where artifact downloads stage their trees, below the
// models directory (pkg/modelartifacts).
var partialTreesDir = filepath.Join(".artifacts", ".partial")

// StagingSource is the staging tier: working directories of image downloads
// that a crash left in the staging directory, partial artifact trees, and
// .partial files of interrupted downloads in the models directory. It only
// lists items whose newest file is older than Idle, and only names that
// LocalAI writes.
type StagingSource struct {
	// ModelsPath and StagingPath are the directories the tier owns. Either
	// may be empty.
	ModelsPath, StagingPath string
	// Idle is the minimum silence of an item; StagingIdle when 0.
	Idle time.Duration
	Now  func() time.Time
}

type stagingRef struct{ root, path string }

// Tier is TierStaging.
func (s *StagingSource) Tier() Tier { return TierStaging }

func (s *StagingSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *StagingSource) idle() time.Duration {
	if s.Idle > 0 {
		return s.Idle
	}
	return StagingIdle
}

// Candidates lists the abandoned items, oldest first.
func (s *StagingSource) Candidates(ctx context.Context) ([]Candidate, error) {
	now := s.now()
	var out []Candidate
	add := func(root, path, reason string) {
		size, newest := treeInfo(path, now)
		if newest.IsZero() || now.Sub(newest) < s.idle() {
			return
		}
		out = append(out, Candidate{ID: rel(root, path), Size: size, LastUsed: newest, Reason: reason, Ref: stagingRef{root, path}})
	}
	if s.StagingPath != "" {
		entries, _ := os.ReadDir(s.StagingPath)
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), ociStagingPrefix) {
				add(s.StagingPath, filepath.Join(s.StagingPath, e.Name()), "abandoned download staging")
			}
		}
	}
	if s.ModelsPath != "" {
		trees := filepath.Join(s.ModelsPath, partialTreesDir)
		entries, _ := os.ReadDir(trees)
		for _, e := range entries {
			if e.IsDir() {
				add(s.ModelsPath, filepath.Join(trees, e.Name()), "abandoned partial artifact")
			}
		}
		_ = filepath.WalkDir(s.ModelsPath, func(p string, d fs.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				return nil
			}
			if d.IsDir() {
				// Trees are listed above; never descend into them or the
				// artifact store.
				if strings.HasPrefix(d.Name(), ".") && p != s.ModelsPath {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), downloader.PartialFileSuffix) {
				add(s.ModelsPath, p, "abandoned partial download")
			}
			return nil
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastUsed.Before(out[j].LastUsed) })
	return out, nil
}

// Delete removes one item. It looks again that the item is still idle.
func (s *StagingSource) Delete(_ context.Context, c Candidate) error {
	ref, ok := c.Ref.(stagingRef)
	if !ok {
		return nil
	}
	if _, newest := treeInfo(ref.path, s.now()); !newest.IsZero() && s.now().Sub(newest) < s.idle() {
		return ErrSkipped
	}
	return removeBelow(ref.root, ref.path)
}
