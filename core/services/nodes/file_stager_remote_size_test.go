package nodes

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("HTTPFileStager.RemoteFileSize", func() {
	var (
		modelsDir string
		stager    *HTTPFileStager
	)

	BeforeEach(func() {
		modelsDir = GinkgoT().TempDir()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		server, err := StartFileTransferServerWithListener(listener, GinkgoT().TempDir(), modelsDir, GinkgoT().TempDir(), "size-token", 0)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(server.Shutdown(context.Background())).To(Succeed()) })
		stager = NewHTTPFileStager(func(string) (string, error) {
			return listener.Addr().String(), nil
		}, "size-token", DirectWorkerNetDialer())
	})

	It("reports the size of the file the node stores under the key", func() {
		path := filepath.Join(modelsDir, "big", "big.gguf")
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, make([]byte, 1234), 0o640)).To(Succeed())

		Expect(stager.RemoteFileSize(context.Background(), "node-1", "models/big/big.gguf")).To(Equal(int64(1234)))
	})

	It("reports a partial upload by the bytes it holds", func() {
		path := filepath.Join(modelsDir, "big", "big.gguf")
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, make([]byte, 600), 0o640)).To(Succeed())
		Expect(os.WriteFile(path+targetSidecarSuffix, []byte(sha256Hex([]byte("the whole file"))), 0o640)).To(Succeed())

		Expect(stager.RemoteFileSize(context.Background(), "node-1", "models/big/big.gguf")).To(Equal(int64(600)))
	})

	It("fails when the node refuses the request", func() {
		wrong := NewHTTPFileStager(func(string) (string, error) {
			return stager.httpAddrFor("node-1")
		}, "wrong-token", DirectWorkerNetDialer())

		_, err := wrong.RemoteFileSize(context.Background(), "node-1", "models/big/big.gguf")
		Expect(err).To(HaveOccurred())
	})

	It("reports 0 for a key the node does not hold", func() {
		Expect(stager.RemoteFileSize(context.Background(), "node-1", "models/big/big.gguf")).To(BeZero())
	})
})

type touchRecorder struct {
	mu      sync.Mutex
	touched []string
}

func (t *touchRecorder) Touch(model, path string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.touched = append(t.touched, model+"|"+path)
}

func (t *touchRecorder) Receive(context.Context, string, string, int64, int64) (func(bool), error) {
	return func(bool) {}, nil
}

var _ = Describe("HTTPFileStager.RemoteFileSize staging model", func() {
	It("keeps the files of the staging model alive on the worker", func() {
		modelsDir := GinkgoT().TempDir()
		path := filepath.Join(modelsDir, "big", "big.gguf")
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, make([]byte, 10), 0o640)).To(Succeed())

		tracker := &touchRecorder{}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		server, err := startFileTransferServer(listener, GinkgoT().TempDir(), modelsDir, GinkgoT().TempDir(), "size-token", 0, nil, nil, nil, tracker)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(server.Shutdown(context.Background())).To(Succeed()) })
		stager := NewHTTPFileStager(func(string) (string, error) {
			return listener.Addr().String(), nil
		}, "size-token", DirectWorkerNetDialer())

		ctx := withStagingModel(context.Background(), "big")
		Expect(stager.RemoteFileSize(ctx, "node-1", "models/big/big.gguf")).To(Equal(int64(10)))

		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		Expect(tracker.touched).To(ConsistOf("big|" + path))
	})
})
