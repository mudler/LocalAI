package downloader_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/mudler/LocalAI/pkg/downloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ContentLength Range fallback", func() {
	// A server may ignore the Range header and answer the probe with a plain
	// 200 and the full body. That reply has no Content-Range, but its
	// Content-Length is the size of the resource.
	It("uses Content-Length when the Range probe gets a full 200 response", func() {
		body := strings.Repeat("x", 5000)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Accept-Ranges", "bytes")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Content-Length", "5000")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(body))
		}))
		defer server.Close()

		size, err := URI(server.URL).ContentLength(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(size).To(Equal(int64(5000)))
	})
})
