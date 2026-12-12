package application

import (
	"os"
	"path/filepath"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/LocalAI/pkg/system"
)

const (
	blobCacheAutoMax   int64 = 10 << 30
	blobCacheAutoMin   int64 = 64 << 20
	blobCacheFreeShare       = 10
)

// useBlobCache gives a filesystem blob store on a network disk a cache on a
// local disk. dir is the folder of the store.
func (a *Application) useBlobCache(blobs blob.Store, dir string) {
	cfg := a.applicationConfig
	plan := planBlobCache(cfg.BlobCachePath, dir,
		filepath.Join(os.TempDir(), system.UserScopedName(), "blob-cache"), promptcache.OSStats{}.Stat)
	if !plan.remote {
		return // a copy next to the blobs would gain nothing
	}
	if plan.networkDisk {
		xlog.Warn("workspace: the blob cache is off: its folder is on a network disk; set --blob-cache-path to a local folder", "path", plan.dir)
		return
	}
	// Attached also when the setting is off, so that a change applies at once.
	c := blob.NewCache(plan.dir, blobCacheSize(func() int { return cfg.BlobCacheSizeMiB }, plan.auto),
		func(path string) (uint64, uint64, error) {
			st, err := promptcache.OSStats{}.Stat(path)
			return st.Free, st.Total, err
		})
	if err := blob.UseCache(blobs, c); err != nil {
		xlog.Warn("workspace: the blob cache is off", "error", err)
		return
	}
	if ctx := cfg.Context; ctx != nil {
		go c.Run(ctx)
	}
}

// blobCacheSize is the limit of the cache in bytes. The setting is read at
// each use: -1 is off, 0 the automatic size and more a size in MiB.
func blobCacheSize(setting func() int, auto int64) func() int64 {
	return func() int64 {
		switch n := setting(); {
		case n < 0:
			return -1
		case n > 0:
			return int64(n) << 20
		}
		return auto
	}
}

type blobCachePlan struct {
	remote      bool // the store is on a network disk
	dir         string
	auto        int64 // the size of the automatic setting, 0 for off
	networkDisk bool  // dir is on a network disk
}

// planBlobCache decides whether a store gets a cache, where, and how large it
// is when the operator set no size.
func planBlobCache(path, store, fallback string, stat func(string) (promptcache.FSStats, error)) blobCachePlan {
	// An unknown file system counts as local, as for the prompt cache.
	statOf := func(p string) promptcache.FSStats {
		for {
			st, err := stat(p)
			if err == nil || filepath.Dir(p) == p {
				return st
			}
			p = filepath.Dir(p) // the folder is not made yet
		}
	}
	if !statOf(store).Network {
		return blobCachePlan{}
	}
	p := blobCachePlan{remote: true, dir: path}
	if p.dir == "" {
		p.dir = fallback
	}
	disk := statOf(p.dir)
	p.networkDisk = disk.Network
	if !disk.Network {
		p.auto = int64(min(disk.Free/blobCacheFreeShare, uint64(blobCacheAutoMax))) // #nosec G115 -- capped at 10 GiB
		if p.auto < blobCacheAutoMin {
			p.auto = 0
		}
	}
	return p
}
