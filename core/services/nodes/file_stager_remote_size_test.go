package nodes

import (
	"context"
	"net"
	"os"
	"path/filepath"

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
