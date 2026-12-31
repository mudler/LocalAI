// SPDX-License-Identifier: MIT

package http_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	localhttp "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/services/replication"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Passive replica forwarding", func() {
	var store *replication.Store
	pair, catalog := strings.Repeat("p", 48), strings.Repeat("c", 48)
	BeforeEach(func() {
		var err error
		store, err = replication.OpenStore(GinkgoT().TempDir(), 7)
		Expect(err).NotTo(HaveOccurred())
	})
	call := func(handler http.Handler, method, path, key string) *httptest.ResponseRecorder {
		GinkgoHelper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader("example input"))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-Forwarded-Prefix", "/untrusted")
		r.Header.Set("X-Forwarded-For", "203.0.113.5")
		handler.ServeHTTP(w, r)
		return w
	}
	It("does not forward by default, and refuses unsafe pairing and origin settings", func() {
		_, err := localhttp.ReplicaHandler(store, pair, pair, "")
		Expect(err).To(HaveOccurred())
		_, err = localhttp.ReplicaHandler(store, pair, catalog, "http://example.org")
		Expect(err).To(HaveOccurred())
		h, err := localhttp.ReplicaHandler(store, pair, catalog, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(call(h, "POST", "/v1/chat/completions", "user").Code).To(Equal(404))
		Expect(call(h, "GET", "/v1/models", catalog).Code).To(Equal(503))
		Expect(call(h, "GET", "/replication/v1/history", "user").Code).To(Equal(401))
		Expect(call(h, "GET", "/replication/v1/history", pair).Code).To(Equal(200))
	})
	It("forwards inference and ordinary reads to the primary with the caller's identity, never a receiver key", func() {
		var calls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Header.Get("Authorization") != "Bearer regular" || r.Header.Get("LocalAI-Replica-Hop") != "1" ||
				r.Header.Get("X-Forwarded-Prefix") != "" || r.Header.Get("X-Forwarded-For") == "203.0.113.5" {
				w.WriteHeader(403)
				return
			}
			b, _ := io.ReadAll(r.Body)
			w.WriteHeader(201)
			_, _ = w.Write([]byte(r.Method + " " + r.URL.String() + " " + string(b)))
		}))
		defer primary.Close()
		h, err := localhttp.ReplicaHandler(store, pair, catalog, primary.URL+"/base")
		Expect(err).NotTo(HaveOccurred())
		Expect(call(h, "POST", "/v1/chat/completions?stream=true", "regular").Body.String()).To(Equal("POST /base/v1/chat/completions?stream=true example input"))
		Expect(call(h, "GET", "/v1/models", "regular").Code).To(Equal(201))
		for _, key := range []string{pair, catalog} {
			Expect(call(h, "POST", "/api/settings", key).Code).To(Equal(403))
		}
		Expect(call(h, "GET", "/replication/v1/current", "regular").Code).To(Equal(401))
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("LocalAI-Replica-Hop", "1")
		h.ServeHTTP(w, r)
		Expect(w.Code).To(Equal(508))
		for _, header := range []http.Header{
			{"Authorization": {"bearer  " + pair}},
			{"Authorization": {"Bearer regular", "Bearer " + catalog}},
			{"X-Api-Key": {catalog}},
			{"Xi-Api-Key": {pair}},
			{"Cookie": {"token=" + pair}},
		} {
			req := httptest.NewRequest("POST", "/api/settings", nil)
			req.Header = header
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			Expect(res.Code).To(Equal(403))
		}
		Expect(calls.Load()).To(Equal(int32(2)))
		primary.Close()
		Expect(call(h, "POST", "/v1/chat/completions", "regular").Code).To(Equal(502))
	})
	It("serves just the activated configured names, without secrets or application workers", func() {
		ctx := context.Background()
		models := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(models, "my.yaml"), []byte("name: test-model\napi_key: private-value\n"), 0600)).To(Succeed())
		tree := &replication.Tree{Info: replication.Dataset{ID: "core.models", Format: "tree", Version: 1, Modes: []string{replication.Full}}, Roots: []replication.Root{{Dir: models, Prefix: "models"}}}
		p, _, err := replication.Publish(ctx, store, tree, replication.Policy{Mode: replication.Full, IntervalSeconds: 5})
		Expect(err).NotTo(HaveOccurred())
		h, err := localhttp.ReplicaHandler(store, pair, catalog, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(call(h, "GET", "/v1/models", catalog).Code).To(Equal(503))
		Expect(store.Activate(ctx, replication.RecoverySet{Protocol: 1, Points: map[string]string{"core.models": p.ID}})).To(Succeed())
		w := call(h, "GET", "/v1/models", catalog)
		Expect(w.Code).To(Equal(200))
		Expect(w.Header().Get("LocalAI-Replica-Point")).To(Equal(p.ID))
		Expect(w.Body.String()).To(ContainSubstring("test-model"))
		Expect(w.Body.String()).NotTo(ContainSubstring("private-value"))
		Expect(call(h, "GET", "/models?filter=x", catalog).Code).To(Equal(400))
	})
})
