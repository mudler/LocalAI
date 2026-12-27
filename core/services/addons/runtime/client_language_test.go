// SPDX-License-Identifier: MIT
package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The language of an add-on call", func() {
	// recording is a client whose add-on keeps the raw request of each route.
	recording := func(level uint64) (*Client, func(path string) map[string]json.RawMessage) {
		var mu sync.Mutex
		got := map[string]map[string]json.RawMessage{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			var wire struct {
				Request  map[string]json.RawMessage `json:"request"`
				Envelope struct {
					Request map[string]json.RawMessage `json:"request"`
				} `json:"envelope"`
			}
			_ = json.Unmarshal(b, &wire)
			req := wire.Request
			if req == nil {
				req = wire.Envelope.Request
			}
			mu.Lock()
			got[r.URL.Path] = req
			mu.Unlock()
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		DeferCleanup(srv.Close)
		c, e := newClient(Registration{AddonID: "sample", Generation: 1, Endpoint: srv.URL}, strings.Repeat("a", 64), contract.DefaultLimits())
		Expect(e).NotTo(HaveOccurred())
		c.accept = true
		c.featureLevel = level
		return c, func(path string) map[string]json.RawMessage {
			mu.Lock()
			defer mu.Unlock()
			return got[path]
		}
	}
	ctx := contract.WithLanguage(context.Background(), "it")

	It("is sent to an add-on of the level, on a read and a preview", func() {
		c, sent := recording(contract.LanguageFeatureLevel)
		_, _ = c.Read(ctx, envelope("read"))
		_, _ = c.Preview(ctx, envelope("preview"))
		for _, path := range []string{"/read", "/preview"} {
			Expect(string(sent(path)["language"])).To(Equal(`"it"`), path)
		}
	})
	It("is sent with the apply that follows a confirmation, which writes the undo summary", func() {
		c, sent := recording(contract.LanguageFeatureLevel)
		_, _ = c.Apply(ctx, envelope("apply"), contract.Revision{Schema: 1})
		Expect(string(sent("/apply")["language"])).To(Equal(`"it"`))
	})
	It("is not sent to an add-on of an older level", func() {
		c, sent := recording(contract.LanguageFeatureLevel - 1)
		_, _ = c.Read(ctx, envelope("read"))
		Expect(sent("/read")).NotTo(BeNil())
		Expect(sent("/read")).NotTo(HaveKey("language"))
	})
	It("is absent when the host does not know it, and drops what a caller put in the request", func() {
		c, sent := recording(contract.LanguageFeatureLevel)
		v := envelope("read")
		v.Request.Language = "de"
		_, _ = c.Read(context.Background(), v)
		Expect(sent("/read")).NotTo(HaveKey("language"))
		_, _ = c.Read(ctx, v)
		Expect(string(sent("/read")["language"])).To(Equal(`"it"`))
	})
})
