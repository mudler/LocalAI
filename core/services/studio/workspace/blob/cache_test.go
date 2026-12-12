package blob_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

var _ = Describe("Cache", func() {
	var (
		ctx                = context.Background()
		storeDir, cacheDir string
		limit              atomic.Int64
		cache              *blob.Cache
	)
	BeforeEach(func() {
		storeDir, cacheDir = GinkgoT().TempDir(), filepath.Join(GinkgoT().TempDir(), "c")
		limit.Store(1 << 20)
		cache = blob.NewCache(cacheDir, limit.Load, nil)
	})

	fsStore := func() blob.Store {
		s, err := blob.NewFS(storeDir)
		Expect(err).ToNot(HaveOccurred())
		Expect(blob.UseCache(s, cache)).To(Succeed())
		return s
	}
	put := func(s blob.Store, content string) string {
		GinkgoHelper()
		sha, _, err := s.Put(ctx, strings.NewReader(content), 0)
		Expect(err).ToNot(HaveOccurred())
		return sha
	}
	tree := func() (string, *os.Root) {
		dir := GinkgoT().TempDir()
		root, err := os.OpenRoot(dir)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = root.Close() })
		return dir, root
	}
	link := func(c context.Context, s blob.Store, sha string) (string, error) {
		dir, root := tree()
		if err := s.LinkTo(c, sha, root, "f"); err != nil {
			Expect(filepath.Join(dir, "f")).ToNot(BeAnExistingFile())
			return "", err
		}
		b, err := os.ReadFile(filepath.Join(dir, "f"))
		return string(b), err
	}
	stored := func(sha string) string { return filepath.Join(storeDir, sha[:2], sha[2:4], sha) }
	// entry is where the cache in dir keeps sha.
	entry := func(dir, sha string) string {
		return filepath.Join(dir, "localai-blob-cache", sha[:2], sha[2:4], sha)
	}

	It("does not read the store again, and gives a copy of its own", func() {
		s := fsStore()
		sha := put(s, "hello")
		Expect(link(ctx, s, sha)).To(Equal("hello"))
		Expect(os.Remove(stored(sha))).To(Succeed()) // the store cannot be read now

		dir, root := tree()
		Expect(s.LinkTo(ctx, sha, root, "f")).To(Succeed())
		out, err := os.Stat(filepath.Join(dir, "f"))
		Expect(err).ToNot(HaveOccurred())
		kept, err := os.Stat(entry(cacheDir, sha))
		Expect(err).ToNot(HaveOccurred())
		Expect(os.SameFile(out, kept)).To(BeFalse())
		Expect(out.Mode().Perm()).To(Equal(os.FileMode(0o400)))
		Expect(os.Chmod(filepath.Join(dir, "f"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "f"), []byte("spoiled"), 0o600)).To(Succeed())
		Expect(link(ctx, s, sha)).To(Equal("hello"))
	})

	DescribeTable("never serves a damaged entry", func(damage string) {
		s := fsStore()
		sha := put(s, "the right bytes")
		Expect(link(ctx, s, sha)).To(Equal("the right bytes"))
		Expect(os.Chmod(entry(cacheDir, sha), 0o600)).To(Succeed())
		Expect(os.WriteFile(entry(cacheDir, sha), []byte(damage), 0o600)).To(Succeed())
		Expect(link(ctx, s, sha)).To(Equal("the right bytes"))
		Expect(os.ReadFile(entry(cacheDir, sha))).To(Equal([]byte("the right bytes")))
	},
		Entry("truncated", "the ri"),
		Entry("empty", ""),
		Entry("changed", "the wrong bytes"),
	)

	It("serves what the filesystem store holds, but does not keep bytes that do not match", func() {
		s := fsStore()
		sha := put(s, "good")
		Expect(os.Chmod(stored(sha), 0o600)).To(Succeed())
		Expect(os.WriteFile(stored(sha), []byte("bad"), 0o600)).To(Succeed())
		Expect(link(ctx, s, sha)).To(Equal("bad"))
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
	})

	It("is not found for an unknown blob, and leaves nothing", func() {
		_, err := link(ctx, fsStore(), strings.Repeat("a", 64))
		Expect(err).To(MatchError(workspace.ErrNotFound))
	})

	It("copies without a cache when its folder cannot be made", func() {
		s := fsStore()
		Expect(os.WriteFile(cacheDir, nil, 0o600)).To(Succeed()) // a file is in the way
		Expect(link(ctx, s, put(s, "x"))).To(Equal("x"))
	})

	It("adds nothing for a request that keeps nothing", func() {
		s := fsStore()
		sha := put(s, "secret")
		Expect(link(privacy.WithLevel(ctx, privacy.ZeroRetention), s, sha)).To(Equal("secret"))
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
	})

	It("is not used when off, and the sweep then empties it", func() {
		s := fsStore()
		sha := put(s, "x")
		Expect(link(ctx, s, sha)).To(Equal("x"))
		limit.Store(-1)
		cache.Sweep()
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
		Expect(link(ctx, s, sha)).To(Equal("x"))
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
	})

	It("drops the entry of a blob the store removes", func() {
		s := fsStore()
		sha := put(s, "x")
		Expect(link(ctx, s, sha)).To(Equal("x"))
		Expect(s.(blob.Remover).Remove(ctx, sha)).To(Succeed())
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
		_, err := link(ctx, s, sha)
		Expect(err).To(MatchError(workspace.ErrNotFound))
	})

	age := func(sha string, d time.Duration) {
		GinkgoHelper()
		then := time.Now().Add(-d)
		Expect(os.Chtimes(entry(cacheDir, sha), then, then)).To(Succeed())
	}

	It("removes what was not used for a day, and only names it makes", func() {
		s := fsStore()
		old, used := put(s, "old"), put(s, "used")
		for _, sha := range []string{old, used} {
			_, err := link(ctx, s, sha)
			Expect(err).ToNot(HaveOccurred())
			age(sha, blob.CacheIdleTTL+time.Hour)
		}
		Expect(link(ctx, s, used)).To(Equal("used")) // a use keeps it
		foreign := filepath.Join(cacheDir, "localai-blob-cache", "notes.txt")
		Expect(os.WriteFile(foreign, nil, 0o600)).To(Succeed())
		then := time.Now().Add(-1000 * time.Hour)
		Expect(os.Chtimes(foreign, then, then)).To(Succeed())
		cache.Sweep()
		Expect(entry(cacheDir, old)).ToNot(BeAnExistingFile())
		Expect(entry(cacheDir, used)).To(BeAnExistingFile())
		Expect(foreign).To(BeAnExistingFile())
	})

	It("stays below the limit and keeps what was used last", func() {
		limit.Store(8000)
		s := fsStore()
		var shas []string
		for i := range 30 {
			sha := put(s, fmt.Sprintf("%0900d", i))
			_, err := link(ctx, s, sha)
			Expect(err).ToNot(HaveOccurred())
			shas = append(shas, sha)
			if i < 29 {
				age(sha, time.Duration(30-i)*time.Minute)
			}
		}
		var total int64
		Expect(filepath.Walk(cacheDir, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				total += fi.Size()
			}
			return err
		})).To(Succeed())
		Expect(total).To(BeNumerically("<=", 8000+900))
		Expect(entry(cacheDir, shas[29])).To(BeAnExistingFile())
		Expect(entry(cacheDir, shas[0])).ToNot(BeAnExistingFile())
	})

	It("does not keep a file that would push out most of the others", func() {
		limit.Store(8000)
		s := fsStore()
		sha := put(s, strings.Repeat("x", 2000))
		Expect(link(ctx, s, sha)).To(HaveLen(2000))
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
	})

	// Regressions: the folder the operator names may hold anything, the
	// blobs themselves included.
	Describe("in a folder the operator names", func() {
		files := func(dir string) []string {
			var out []string
			Expect(filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					out = append(out, p)
				}
				return err
			})).To(Succeed())
			return out
		}

		DescribeTable("refuses one that overlaps the blob folder, and removes no blob", func(at func(store string) string) {
			s, err := blob.NewFS(storeDir)
			Expect(err).ToNot(HaveOccurred())
			sha := put(s, "a real blob")
			before := files(storeDir)
			bad := blob.NewCache(at(storeDir), limit.Load, nil)
			Expect(blob.UseCache(s, bad)).To(MatchError(ContainSubstring("overlap")))
			for _, n := range []int64{-1, 1, 1 << 20} {
				limit.Store(n)
				Expect(link(ctx, s, sha)).To(Equal("a real blob"))
				bad.Sweep()
			}
			Expect(files(storeDir)).To(Equal(before))
		},
			Entry("the same folder", func(s string) string { return s }),
			Entry("inside it", func(s string) string { return filepath.Join(s, "sub", "cache") }),
			Entry("above it", filepath.Dir),
			Entry("a link to it", func(s string) string {
				l := filepath.Join(GinkgoT().TempDir(), "l")
				Expect(os.Symlink(s, l)).To(Succeed())
				return l
			}),
		)

		It("changes no mode and removes nothing outside its own folder, also when off", func() {
			// A folder with the layout of a blob store, as another store has.
			other, err := blob.NewFS(cacheDir)
			Expect(err).ToNot(HaveOccurred())
			kept := put(other, "of another store")
			Expect(os.Chmod(cacheDir, 0o755)).To(Succeed())
			s := fsStore()
			Expect(link(ctx, s, put(s, "x"))).To(Equal("x"))
			limit.Store(-1)
			cache.Sweep()
			Expect(filepath.Join(cacheDir, kept[:2], kept[2:4], kept)).To(BeAnExistingFile())
			st, err := os.Stat(cacheDir)
			Expect(err).ToNot(HaveOccurred())
			Expect(st.Mode().Perm()).To(Equal(os.FileMode(0o755)))
		})

		DescribeTable("leaves a folder of its name that it did not make", func(mode os.FileMode, marked bool) {
			sub := filepath.Join(cacheDir, "localai-blob-cache")
			Expect(os.MkdirAll(sub, 0o700)).To(Succeed())
			s := fsStore()
			sha := put(s, "x")
			planted := filepath.Join(sub, sha[:2], sha[2:4], sha)
			Expect(os.MkdirAll(filepath.Dir(planted), 0o700)).To(Succeed())
			Expect(os.WriteFile(planted, []byte("x"), 0o600)).To(Succeed())
			if marked {
				Expect(os.WriteFile(filepath.Join(sub, ".localai-blob-cache"), nil, 0o600)).To(Succeed())
			}
			Expect(os.Chmod(sub, mode)).To(Succeed())
			Expect(link(ctx, s, sha)).To(Equal("x"))
			limit.Store(-1)
			cache.Sweep()
			Expect(planted).To(BeAnExistingFile())
			st, err := os.Stat(sub)
			Expect(err).ToNot(HaveOccurred())
			Expect(st.Mode().Perm()).To(Equal(mode))
		},
			Entry("without the marker", os.FileMode(0o700), false),
			Entry("open to others", os.FileMode(0o755), true),
		)
	})

	It("works at once when a setting that was off turns on", func() {
		limit.Store(-1)
		s := fsStore()
		sha := put(s, "x")
		Expect(link(ctx, s, sha)).To(Equal("x"))
		Expect(entry(cacheDir, sha)).ToNot(BeAnExistingFile())
		limit.Store(1 << 20)
		Expect(link(ctx, s, sha)).To(Equal("x"))
		Expect(entry(cacheDir, sha)).To(BeAnExistingFile())
	})

	It("stops adding and shrinks when the disk fills after the start", func() {
		var free atomic.Uint64
		free.Store(50)
		cache = blob.NewCache(cacheDir, limit.Load, func(string) (uint64, uint64, error) {
			return free.Load(), 100, nil // it leaves 10 free
		})
		s := fsStore()
		one, two, three := put(s, "one-123456"), put(s, "two-123456"), put(s, "three-1234")
		for i, sha := range []string{one, two} {
			_, err := link(ctx, s, sha)
			Expect(err).ToNot(HaveOccurred())
			age(sha, time.Duration(10-i)*time.Minute)
		}
		free.Store(5)
		Expect(link(ctx, s, three)).To(Equal("three-1234"))
		Expect(entry(cacheDir, three)).ToNot(BeAnExistingFile())
		cache.Sweep() // 5 bytes short: the oldest goes
		Expect(entry(cacheDir, one)).ToNot(BeAnExistingFile())
		Expect(entry(cacheDir, two)).To(BeAnExistingFile())
	})
})
