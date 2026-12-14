package application

import (
	"errors"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/promptcache"
)

var _ = Describe("the blob cache of a filesystem store", func() {
	// Paths below /net are on a network disk; /data/chats/blobs is not made.
	stat := func(free uint64) func(string) (promptcache.FSStats, error) {
		return func(p string) (promptcache.FSStats, error) {
			if strings.HasSuffix(p, "/blobs") {
				return promptcache.FSStats{}, errors.New("not there")
			}
			return promptcache.FSStats{Network: strings.HasPrefix(p, "/net"), Free: free}, nil
		}
	}
	plan := func(path, store string, free uint64) blobCachePlan {
		return planBlobCache(path, store, "/tmp/c", stat(free))
	}

	It("is made only for a store on a network disk", func() {
		Expect(plan("", "/net/chats/blobs", 500<<30)).To(Equal(blobCachePlan{remote: true, dir: "/tmp/c", auto: 10 << 30}))
		Expect(plan("/fast/c", "/data/chats/blobs", 500<<30)).To(Equal(blobCachePlan{}))
	})
	It("is off in a folder on a network disk", func() {
		Expect(plan("/net/cache", "/net/chats/blobs", 500<<30)).To(Equal(
			blobCachePlan{remote: true, dir: "/net/cache", networkDisk: true}))
	})
	It("takes a tenth of a small disk, and nothing from a full one", func() {
		Expect(plan("", "/net/b", 20<<30).auto).To(Equal(int64(2 << 30)))
		Expect(plan("", "/net/b", 100<<20).auto).To(BeZero())
	})
	It("follows a change of the setting, also after a start with it off", func() {
		setting := -1
		size := blobCacheSize(func() int { return setting }, 500)
		Expect(size()).To(Equal(int64(-1)))
		setting = 0
		Expect(size()).To(Equal(int64(500)))
		setting = 2
		Expect(size()).To(Equal(int64(2 << 20)))
	})
})
