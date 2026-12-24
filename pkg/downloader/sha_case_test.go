package downloader_test

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	. "github.com/mudler/LocalAI/pkg/downloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A SHA256 is a hex string, and hex is case-insensitive: a gallery entry that
// writes the digest in upper case (as PowerShell's Get-FileHash prints it)
// names the same file as one that writes it in lower case.
var _ = Describe("DownloadFile with an upper-case SHA256", func() {
	var (
		content    = []byte("model weights")
		upperSHA   = strings.ToUpper(fmt.Sprintf("%x", sha256.Sum256(content)))
		noProgress = func(string, string, string, float64) {}
	)

	serve := func(hits *atomic.Int32) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			_, _ = w.Write(content)
		}))
		DeferCleanup(srv.Close)
		return srv
	}

	It("accepts the downloaded file", func() {
		var hits atomic.Int32
		srv := serve(&hits)
		dest := filepath.Join(GinkgoT().TempDir(), "model.bin")

		Expect(URI(srv.URL).DownloadFile(dest, upperSHA, 1, 1, noProgress)).To(Succeed())

		got, err := os.ReadFile(dest)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(content))
	})

	It("does not download again a file that is already there", func() {
		var hits atomic.Int32
		srv := serve(&hits)
		dest := filepath.Join(GinkgoT().TempDir(), "model.bin")
		Expect(os.WriteFile(dest, content, 0600)).To(Succeed())

		Expect(URI(srv.URL).DownloadFile(dest, upperSHA, 1, 1, noProgress)).To(Succeed())
		Expect(hits.Load()).To(BeZero())
	})
})
