package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// objectS3 serves the objects it holds by the last part of their key.
type objectS3 struct {
	mu      sync.Mutex
	objects map[string]string
	gets    int
}

func (s *objectS3) put(key, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = content
}

func (s *objectS3) getCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets
}

func (s *objectS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	content, ok := s.objects[strings.TrimPrefix(r.URL.Path, "/bucket/")]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method == http.MethodGet {
		s.gets++
	}
	http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
}

func sha256Of(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

var _ = Describe("The sha256 sidecar of a file staged from S3", func() {
	const key = "models/m.gguf"
	var (
		s3       *objectS3
		fm       *storage.FileManager
		cacheDir string
		path     string
		sidecar  string
	)

	BeforeEach(func() {
		s3 = &objectS3{objects: map[string]string{key: "weights-1"}}
		server := httptest.NewServer(s3)
		DeferCleanup(server.Close)
		store, err := storage.NewS3Store(context.Background(), storage.S3Config{
			Endpoint: server.URL, Region: "us-east-1", Bucket: "bucket",
			AccessKeyID: "key", SecretAccessKey: "secret", ForcePathStyle: true,
		})
		Expect(err).ToNot(HaveOccurred())
		cacheDir = filepath.Join(canonicalWorkerTempDir(), "cache")
		fm, err = storage.NewFileManager(store, cacheDir)
		Expect(err).ToNot(HaveOccurred())
		path = filepath.Join(cacheDir, "models", "m.gguf")
		sidecar = path + ".sha256"
	})

	ensure := func(sha string) {
		GinkgoHelper()
		got, err := ensureWorkerFile(context.Background(), fm, nil, key, sha)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(path))
	}
	expectSidecar := func(content string) {
		GinkgoHelper()
		Expect(os.ReadFile(sidecar)).To(BeEquivalentTo(sha256Of(content)))
		file, err := os.Stat(path)
		Expect(err).ToNot(HaveOccurred())
		side, err := os.Stat(sidecar)
		Expect(err).ToNot(HaveOccurred())
		Expect(side.ModTime().Before(file.ModTime())).To(BeFalse(), "a sidecar older than its file is ignored")
	}

	It("holds the known sha256", func() {
		ensure(strings.ToUpper(sha256Of("weights-1")))
		expectSidecar("weights-1")
	})

	It("holds the sha256 of the downloaded bytes when none is known", func() {
		ensure("")
		expectSidecar("weights-1")
	})

	DescribeTable("is kept, without another hash, while the file does not change",
		func(sha string) {
			ensure(sha)
			before, err := os.Stat(sidecar)
			Expect(err).ToNot(HaveOccurred())

			By("changing the bytes under the same size and time, which only a hash would notice")
			info, err := os.Stat(path)
			Expect(err).ToNot(HaveOccurred())
			Expect(os.WriteFile(path, []byte("weights-X"), 0600)).To(Succeed())
			Expect(os.Chtimes(path, info.ModTime(), info.ModTime())).To(Succeed())

			ensure(sha)
			after, err := os.Stat(sidecar)
			Expect(err).ToNot(HaveOccurred())
			Expect(os.SameFile(before, after)).To(BeTrue(), "the sidecar was written again")
			Expect(s3.getCount()).To(Equal(1))
		},
		Entry("with a known sha256", sha256Of("weights-1")),
		Entry("with an unknown sha256", ""),
	)

	It("is replaced with the content under the same key", func() {
		ensure(sha256Of("weights-1"))
		s3.put(key, "weights-2")
		ensure(sha256Of("weights-2"))
		Expect(os.ReadFile(path)).To(BeEquivalentTo("weights-2"))
		expectSidecar("weights-2")
	})

	It("is written again when it is missing or older than the file", func() {
		ensure("")
		Expect(os.Remove(sidecar)).To(Succeed())
		ensure("")
		expectSidecar("weights-1")

		old := time.Now().Add(-time.Hour)
		Expect(os.Chtimes(sidecar, old, old)).To(Succeed())
		ensure("")
		expectSidecar("weights-1")
	})

	It("is not older than a file with a time in the future", func() {
		ensure("")
		later := time.Now().Add(time.Hour)
		Expect(os.Chtimes(path, later, later)).To(Succeed())
		Expect(storage.WriteSHA256Sidecar(path, sha256Of("weights-1"))).To(Succeed())
		expectSidecar("weights-1")
	})

	It("goes away with the file", func() {
		ensure("")
		Expect(fm.EvictCache(key)).To(Succeed())
		Expect(sidecar).ToNot(BeAnExistingFile())
	})

	It("does not stay beside an object that does not have the expected sha256", func() {
		ensure(sha256Of("weights-1"))
		_, err := ensureWorkerFile(context.Background(), fm, nil, key, sha256Of("weights-2"))
		Expect(err).To(MatchError(ContainSubstring(storage.SHA256MismatchText)))
		Expect(path).ToNot(BeAnExistingFile())
		Expect(sidecar).ToNot(BeAnExistingFile())
	})

	It("is not written for an ephemeral key, nor for a sidecar", func() {
		for _, other := range []string{"ephemeral/inputs/req-1/a.wav", "models/other.gguf.sha256"} {
			s3.put(other, "data")
			got, err := ensureWorkerFile(context.Background(), fm, nil, other, "")
			Expect(err).ToNot(HaveOccurred())
			Expect(got + ".sha256").ToNot(BeAnExistingFile())
		}
	})

	It("is left out of a directory listing, unless its file is not there", func() {
		models := filepath.Join(filepath.Dir(cacheDir), "models")
		Expect(os.MkdirAll(models, 0750)).To(Succeed())
		for _, name := range []string{"m.gguf", "m.gguf.sha256", "shipped.sha256"} {
			Expect(os.WriteFile(filepath.Join(models, name), []byte("x"), 0600)).To(Succeed())
		}
		v := &fileStagingVerbs{cfg: &Config{ModelsPath: models}, fm: fm, cacheDir: cacheDir}
		reply := v.listDir(context.Background(), workerctl.FileListDirRequest{KeyPrefix: "models/"})
		Expect(reply.Error).To(BeEmpty())
		Expect(reply.Files).To(ConsistOf("m.gguf", "shipped.sha256"))
	})
})
