package galleryop

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/gallery"
)

// filePositions tells which file of an operation a progress report is about,
// so the activity list can say "file 2 of 3" for a model with several files.
// The downloader reports the path it writes to (the destination with a
// .partial suffix while the file downloads), not the place of the file in the
// list, and its status callback is shared by every caller, so the place is
// found here by name.
type filePositions struct {
	mu    sync.Mutex
	known []string
	seen  []string
}

func newFilePositions(files []gallery.File) *filePositions {
	p := &filePositions{}
	for _, f := range files {
		p.known = append(p.known, filepath.Base(filepath.FromSlash(f.Filename)))
	}
	return p
}

// of returns the place of the file (from 1) and the number of files. A file
// of the known list gets its place in that list. Without a list, or for a
// file that is not in it, the place is the order the files started in and the
// count is 0 (unknown).
func (p *filePositions) of(fileName string) (index, count int) {
	if fileName == "" {
		return 0, 0
	}
	base := strings.TrimSuffix(filepath.Base(fileName), ".partial")
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, k := range p.known {
		if k == base {
			return i + 1, len(p.known)
		}
	}
	for i, s := range p.seen {
		if s == base {
			return i + 1, 0
		}
	}
	p.seen = append(p.seen, base)
	return len(p.seen), 0
}
