package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
)

// fakeSource is a store that takes time to read and counts the reads that run
// at once.
type fakeSource struct {
	content string
	delay   time.Duration
	onRead  func()

	mu               sync.Mutex
	reads, now, peak int
	gone             bool
}

func (f *fakeSource) sha() string {
	h := sha256.Sum256([]byte(f.content))
	return hex.EncodeToString(h[:])
}

func (f *fakeSource) read(context.Context, string) (io.ReadCloser, int64, error) {
	f.mu.Lock()
	f.reads++
	f.now++
	f.peak = max(f.peak, f.now)
	f.mu.Unlock()
	time.Sleep(f.delay)
	f.mu.Lock()
	f.now--
	f.mu.Unlock()
	if f.onRead != nil {
		f.onRead()
	}
	return io.NopCloser(strings.NewReader(f.content)), int64(len(f.content)), nil
}

func (f *fakeSource) holds(string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.gone
}

func copies(ctx context.Context, c *Cache, src *fakeSource, n int) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	root, err := os.OpenRoot(dir)
	Expect(err).ToNot(HaveOccurred())
	defer func() { _ = root.Close() }()
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer GinkgoRecover()
			defer wg.Done()
			Expect(c.linkTo(ctx, src.sha(), root, fmt.Sprint(i), src)).To(Succeed())
			Expect(os.ReadFile(filepath.Join(dir, fmt.Sprint(i)))).To(Equal([]byte(src.content)))
		}()
	}
	wg.Wait()
}

var _ = Describe("Cache with several copies of one blob", func() {
	var src *fakeSource
	var limit int64
	var free uint64
	var cache *Cache
	BeforeEach(func() {
		src = &fakeSource{content: strings.Repeat("x", 100), delay: 20 * time.Millisecond}
		limit, free = 1<<20, 1<<40
		cache = NewCache(GinkgoT().TempDir(), func() int64 { return limit }, func(string) (uint64, uint64, error) {
			return free, 1 << 40, nil
		})
	})

	It("reads the store once, also for a later tree", func() {
		copies(context.Background(), cache, src, 16)
		copies(context.Background(), cache, src, 16)
		Expect(src.reads).To(Equal(1))
	})

	// Regression: what cannot be kept was read once per copy, one at a time.
	DescribeTable("reads what it cannot keep from the store at once", func(set func() context.Context) {
		ctx := set()
		start := time.Now()
		copies(ctx, cache, src, 16)
		Expect(src.peak).To(BeNumerically(">=", 8))
		Expect(time.Since(start)).To(BeNumerically("<", 8*src.delay))
	},
		Entry("a blob over an eighth of the limit", func() context.Context { limit = 400; return context.Background() }),
		Entry("a full disk", func() context.Context { free = 0; return context.Background() }),
		Entry("a request that keeps nothing", func() context.Context {
			return privacy.WithLevel(context.Background(), privacy.ZeroRetention)
		}),
		Entry("a fill that cannot be written", func() context.Context {
			// A file where the folder of the temporary files must be.
			root, err := cache.open()
			Expect(err).ToNot(HaveOccurred())
			Expect(root.WriteFile(cacheTmpDir, nil, 0o600)).To(Succeed())
			_ = root.Close()
			return context.Background()
		}),
		Entry("an entry that cannot be published", func() context.Context {
			// The first reader publishes nothing; the others go together.
			root, err := cache.open()
			Expect(err).ToNot(HaveOccurred())
			Expect(root.WriteFile(src.sha()[:2], nil, 0o600)).To(Succeed()) // no shard folder
			_ = root.Close()
			return context.Background()
		}),
	)

	// Regression: a blob removed while it was read came back with the fill.
	It("does not keep a blob that was removed during the read", func() {
		src.onRead = func() {
			src.mu.Lock()
			src.gone = true
			src.mu.Unlock()
			cache.remove(src.sha())
		}
		copies(context.Background(), cache, src, 1)
		Expect(filepath.Join(cache.folder(), filepath.FromSlash(entryName(src.sha())))).ToNot(BeAnExistingFile())
	})
})

// BenchmarkCachedTree writes a tree of 400 files with 100 distinct contents
// from a store with reads of 16 ms, 5 at once, as a first sandbox (cold) and
// as a later one (warm).
func BenchmarkCachedTree(b *testing.B) {
	server := make(chan struct{}, 5)
	var sources []*fakeSource
	for i := range 100 {
		sources = append(sources, &fakeSource{content: fmt.Sprintf("%08192d", i), onRead: func() {
			server <- struct{}{}
			time.Sleep(16 * time.Millisecond)
			<-server
		}})
	}
	tree := func(c *Cache) {
		root, err := os.OpenRoot(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		var wg sync.WaitGroup
		pool := make(chan struct{}, 16)
		for i := range 400 {
			wg.Add(1)
			pool <- struct{}{}
			go func() {
				defer func() { <-pool; wg.Done() }()
				src := sources[i%len(sources)]
				if err := c.linkTo(context.Background(), src.sha(), root, fmt.Sprint(i), src); err != nil {
					b.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	open := func(dir string) *Cache { return NewCache(dir, func() int64 { return 1 << 30 }, nil) }
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			tree(open(b.TempDir()))
		}
	})
	b.Run("warm", func(b *testing.B) {
		dir := b.TempDir()
		tree(open(dir))
		for b.Loop() {
			tree(open(dir))
		}
	})
}
