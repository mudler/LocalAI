package promptcache_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing/iotest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/promptcache"
)

// cacheFile lays out a version 2 cache file field by field.
func cacheFile(tokens []int32, media uint32, state int) []byte {
	var list bytes.Buffer
	for _, v := range []any{int32(-1), uint32(1), uint32(len(tokens)), tokens, media} {
		Expect(binary.Write(&list, binary.LittleEndian, v)).To(Succeed())
	}
	var out bytes.Buffer
	for _, v := range []any{
		uint32(0x48434143), uint32(2), uint64(len(tokens)), uint64(0),
		uint64(list.Len()), uint64(state), uint64(0), uint64(0),
	} {
		Expect(binary.Write(&out, binary.LittleEndian, v)).To(Succeed())
	}
	out.Write(list.Bytes())
	out.Write(make([]byte, state))
	return out.Bytes()
}

func seq(from, n int32) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = from + int32(i)
	}
	return out
}

var _ = Describe("The header of a cache file", func() {
	read := func(b []byte) (promptcache.Header, error) {
		return promptcache.ReadHeader(bytes.NewReader(b), int64(len(b)))
	}

	It("gives the tokens, and their hash is the one in the file name", func() {
		h, err := read(cacheFile(seq(100, 128), 0, 4096))
		Expect(err).ToNot(HaveOccurred())
		Expect(h.NTokens).To(Equal(int64(128)))
		Expect(h.Tokens).To(Equal(seq(100, 128)))
		Expect(h.HasMedia).To(BeFalse())
		// SHA-256 of the count as u64 and the tokens as i32, computed apart
		// from this code.
		Expect(promptcache.PrefixHash32(h.Tokens)).To(Equal("376018192c35789f8621f4ea8042ae48"))
	})

	It("hashes a prompt longer than its buffer like a short one", func() {
		long := seq(0, 5000)
		Expect(promptcache.PrefixHash32(long)).To(HaveLen(32))
		Expect(promptcache.PrefixHash32(long)).ToNot(Equal(promptcache.PrefixHash32(long[:4999])))
	})

	It("tells a prompt with media", func() {
		h, err := read(cacheFile(seq(1, 64), 1, 100))
		Expect(err).ToNot(HaveOccurred())
		Expect(h.HasMedia).To(BeTrue())
	})

	DescribeTable("refuses a damaged file",
		func(damage func([]byte) []byte) {
			_, err := read(damage(cacheFile(seq(1, 64), 0, 100)))
			Expect(err).To(MatchError(promptcache.ErrBadFile))
		},
		Entry("other magic", func(b []byte) []byte { b[0]++; return b }),
		Entry("version 3", func(b []byte) []byte { b[4] = 3; return b }),
		Entry("more tokens than the file", func(b []byte) []byte {
			binary.LittleEndian.PutUint64(b[24:], 1<<40)
			return b
		}),
		Entry("sizes that overflow", func(b []byte) []byte {
			binary.LittleEndian.PutUint64(b[32:], ^uint64(0)-10)
			return b
		}),
		Entry("a count above the token part", func(b []byte) []byte {
			binary.LittleEndian.PutUint64(b[8:], 1<<23)
			binary.LittleEndian.PutUint32(b[64:], 1<<23)
			return b
		}),
		Entry("another token list", func(b []byte) []byte { b[60] = 9; return b }),
		Entry("cut in the header", func(b []byte) []byte { return b[:20] }),
		Entry("cut in the state", func(b []byte) []byte { return b[:len(b)-1] }),
		Entry("empty", func([]byte) []byte { return nil }),
	)

	It("fails when the reader ends before the size it was given", func() {
		b := cacheFile(seq(1, 64), 0, 100)
		_, err := promptcache.ReadHeader(bytes.NewReader(b[:100]), int64(len(b)))
		Expect(err).To(MatchError(promptcache.ErrBadFile))
	})
})

var _ = Describe("Storing a copy with its last use", func() {
	var (
		s   *promptcache.DiskStore
		dir string
		k   promptcache.Key
	)
	BeforeEach(func() {
		s = promptcache.NewDiskStore(GinkgoT().TempDir())
		k = promptcache.Key{Backend: "llama-cpp", ModelDir: "00000000000000aa-00000000000000bb", Name: "00000000000000cc-00000000000000dd-000000000000000000000000000000ee.cache"}
		dir = filepath.Join(s.Root, k.Backend, k.ModelDir)
	})

	It("keeps the original time and an entry that is there", func() {
		at := time.Now().Add(-time.Hour)
		Expect(s.PutAt(context.Background(), k, bytes.NewReader([]byte("one")), at)).To(Succeed())
		l, err := s.List(context.Background(), "")
		Expect(err).ToNot(HaveOccurred())
		Expect(l).To(HaveLen(1))
		Expect(l[0].LastUse).To(BeTemporally("~", at, time.Second))

		Expect(s.PutAt(context.Background(), k, bytes.NewReader([]byte("other")), at.Add(-time.Hour))).To(Succeed())
		l, _ = s.List(context.Background(), "")
		Expect(l).To(HaveLen(1))
		Expect(l[0].Size).To(Equal(int64(3)))
		Expect(l[0].LastUse).To(BeTemporally("~", at, time.Second))
	})

	It("leaves nothing of a failed or cancelled copy", func() {
		boom := errors.New("boom")
		r := io.MultiReader(bytes.NewReader([]byte("half")), iotest.ErrReader(boom))
		Expect(s.PutAt(context.Background(), k, r, time.Now())).To(MatchError(boom))
		c, cancel := context.WithCancel(context.Background())
		cancel()
		Expect(s.PutAt(c, k, bytes.NewReader([]byte("x")), time.Now())).To(MatchError(context.Canceled))
		Expect(os.ReadDir(dir)).To(BeEmpty())
	})

	It("sweeps and purges the temporary file of a crash", func() {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		old, fresh := filepath.Join(dir, ".put-"+k.Name+"-1"), filepath.Join(dir, ".put-"+k.Name+"-2")
		for _, f := range []string{old, fresh} {
			Expect(os.WriteFile(f, []byte("x"), 0o600)).To(Succeed())
		}
		past := time.Now().Add(-2 * promptcache.StaleTmpAge)
		Expect(os.Chtimes(old, past, past)).To(Succeed())
		_, err := promptcache.Sweep(context.Background(), s, promptcache.Policy{})
		Expect(err).ToNot(HaveOccurred())
		Expect(old).ToNot(BeAnExistingFile())
		Expect(fresh).To(BeAnExistingFile())

		_, err = promptcache.PurgeNamespace(context.Background(), s, "00000000000000dd")
		Expect(err).ToNot(HaveOccurred())
		Expect(fresh).ToNot(BeAnExistingFile())
	})
})
