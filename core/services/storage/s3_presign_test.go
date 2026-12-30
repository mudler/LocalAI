package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("S3Store presigned URLs", func() {
	var (
		puts, deletes atomic.Int32
		refuseSSE     atomic.Bool
		refuseAll     atomic.Bool
		store         *S3Store
	)
	sum := sha256.Sum256([]byte("state"))
	sha := hex.EncodeToString(sum[:])

	BeforeEach(func() {
		puts.Store(0)
		deletes.Store(0)
		refuseSSE.Store(false)
		refuseAll.Store(false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			switch r.Method {
			case http.MethodPut:
				puts.Add(1)
				if refuseAll.Load() || (refuseSSE.Load() && r.Header.Get("X-Amz-Server-Side-Encryption") != "") {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `<Error><Code>InvalidArgument</Code><Message>no</Message></Error>`)
				}
			case http.MethodDelete:
				deletes.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		DeferCleanup(srv.Close)
		var err error
		store, err = NewS3Store(context.Background(), S3Config{
			Endpoint: srv.URL, Bucket: "b", AccessKeyID: "id", SecretAccessKey: "secret", ForcePathStyle: true,
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("binds an upload to one key, size, sha256 and encryption", func() {
		u, h, err := store.PresignPut(context.Background(), "prompt-cache/x", 5, sha, 15*time.Minute)
		Expect(err).NotTo(HaveOccurred())
		p, err := url.Parse(u)
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Path).To(Equal("/b/prompt-cache/x"))
		Expect(p.Query().Get("X-Amz-Expires")).To(Equal("900"))
		signed := strings.Split(p.Query().Get("X-Amz-SignedHeaders"), ";")
		Expect(signed).To(ContainElements("content-length", "x-amz-checksum-sha256", "x-amz-server-side-encryption"))
		Expect(h.Get("X-Amz-Checksum-Sha256")).To(Equal(base64.StdEncoding.EncodeToString(sum[:])))
		Expect(h.Get("X-Amz-Server-Side-Encryption")).To(Equal("AES256"))
		Expect(h).NotTo(HaveKey("Host"))
		// What the signature covers is what the uploader is told to send.
		for _, name := range signed {
			if name != "host" && name != "content-length" {
				Expect(h.Get(name)).NotTo(BeEmpty(), name)
			}
		}

		_, _, err = store.PresignPut(context.Background(), "prompt-cache/y", 5, sha, time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(puts.Load()).To(Equal(int32(1)), "the endpoint is asked once")
		Expect(deletes.Load()).To(Equal(int32(1)))
	})

	It("leaves the encryption to the bucket when the endpoint refuses AES256", func() {
		refuseSSE.Store(true)
		_, h, err := store.PresignPut(context.Background(), "prompt-cache/x", 5, sha, time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(h).NotTo(HaveKey("X-Amz-Server-Side-Encryption"))
	})

	It("does not take a store that refuses everything for one without encryption", func() {
		refuseAll.Store(true)
		_, _, err := store.PresignPut(context.Background(), "prompt-cache/x", 5, sha, time.Minute)
		Expect(err).To(HaveOccurred())
		refuseAll.Store(false)
		_, h, err := store.PresignPut(context.Background(), "prompt-cache/x", 5, sha, time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(h.Get("X-Amz-Server-Side-Encryption")).To(Equal("AES256"))
	})

	It("refuses a sha256 that is none", func() {
		_, _, err := store.PresignPut(context.Background(), "prompt-cache/x", 5, "abc", time.Minute)
		Expect(err).To(HaveOccurred())
	})

	It("presigns a download", func() {
		u, err := store.PresignGet(context.Background(), "prompt-cache/x", time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(u).To(ContainSubstring("/b/prompt-cache/x?"))
		Expect(u).To(ContainSubstring("X-Amz-Signature="))
	})
})
