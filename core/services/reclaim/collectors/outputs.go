package collectors

import (
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

// Option tunes a collector.
type Option func(*fileLister)

// WithGracePeriod sets how long a file stays protected after its last
// modification. The default is DefaultGracePeriod. Zero switches the grace
// off.
func WithGracePeriod(d time.Duration) Option {
	return func(l *fileLister) { l.grace = d }
}

// WithInUse adds a check for files that are in use right now. A file for
// which it returns true is protected, whatever its age.
func WithInUse(inUse func(path string) bool) Option {
	return func(l *fileLister) { l.inUse = inUse }
}

func newLister(category reclaim.Category, dirs []string, opts []Option) *fileLister {
	l := &fileLister{
		category: category,
		dirs:     append([]string(nil), dirs...),
		grace:    DefaultGracePeriod,
		now:      time.Now,
	}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

// NewOutputs returns the collector of the "outputs" category: the files the
// frontend generates (speech audio, images, video, 3D models, and anything
// else it writes to the generated content directory). dirs are the
// directories to collect, usually just the generated content directory,
// which holds the audio, images, videos and 3d folders. Files in their
// subdirectories are listed too.
//
// An item is one file. Its ID is the absolute file path, its LastUsed is the
// modification time (an access time is not reliable: many filesystems mount
// with noatime or relatime). A file modified within the grace period is
// protected.
func NewOutputs(dirs []string, opts ...Option) reclaim.Collector {
	l := newLister(reclaim.CategoryOutputs, dirs, opts)
	l.recursive = true
	return l
}

// GeneratedDirs returns the directory NewOutputs needs for a generated
// content directory. It exists so the wiring reads the same in every place.
func GeneratedDirs(generatedContentDir string) []string {
	if generatedContentDir == "" {
		return nil
	}
	return []string{filepath.Clean(generatedContentDir)}
}
