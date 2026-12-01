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

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Privacy level of an add-on call", func() {
	// recording is a client whose add-on records the privacy field of each
	// request it gets, by route, and answers as an outage.
	recording := func(level uint64) (*Client, func(path string) (string, bool)) {
		var mu sync.Mutex
		got := map[string]*string{}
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
			if raw, ok := req["privacy"]; ok {
				var p string
				_ = json.Unmarshal(raw, &p)
				got[r.URL.Path] = &p
			} else {
				got[r.URL.Path] = nil
			}
			mu.Unlock()
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		DeferCleanup(srv.Close)
		c, e := newClient(Registration{AddonID: "sample", Generation: 1, Endpoint: srv.URL}, strings.Repeat("a", 64), contract.DefaultLimits())
		Expect(e).NotTo(HaveOccurred())
		c.accept = true
		c.featureLevel = level
		return c, func(path string) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			p, ok := got[path]
			if !ok || p == nil {
				return "", false
			}
			return *p, true
		}
	}

	It("uses the names of the host's levels", func() {
		Expect(contract.PrivacyMemoryOff).To(Equal(privacy.NameMemoryOff))
		Expect(contract.PrivacyZeroRetention).To(Equal(privacy.NameZeroRetention))
	})

	DescribeTable("sends the level of the request to an add-on that declares the privacy feature level",
		func(level privacy.Level, want string) {
			c, privacyOf := recording(contract.PrivacyFeatureLevel)
			ctx := privacy.WithLevel(context.Background(), level)
			_, _ = c.Read(ctx, envelope("read"))
			_, _ = c.Apply(ctx, envelope("apply"), contract.Revision{Schema: 1})
			for _, path := range []string{"/read", "/apply"} {
				got, sent := privacyOf(path)
				if want == "" {
					Expect(sent).To(BeFalse(), path)
					continue
				}
				Expect(sent).To(BeTrue(), path)
				Expect(got).To(Equal(want), path)
			}
		},
		Entry("a normal request carries no level", privacy.Normal, ""),
		Entry("a memory-off request carries memory-off", privacy.MemoryOff, contract.PrivacyMemoryOff),
		Entry("a zero-retention request carries zero-retention", privacy.ZeroRetention, contract.PrivacyZeroRetention),
	)

	It("does not send the field to an add-on of a lower feature level, whose reader would refuse it", func() {
		c, privacyOf := recording(contract.PrivacyFeatureLevel - 1)
		_, _ = c.Read(privacy.WithLevel(context.Background(), privacy.ZeroRetention), envelope("read"))
		_, sent := privacyOf("/read")
		Expect(sent).To(BeFalse())
	})

	It("replaces a level that the caller put in the request with the level of the call", func() {
		c, privacyOf := recording(contract.PrivacyFeatureLevel)
		forged := envelope("read")
		forged.Request.Privacy = contract.PrivacyZeroRetention
		_, _ = c.Read(context.Background(), forged)
		_, sent := privacyOf("/read")
		Expect(sent).To(BeFalse(), "a normal call carries no level, whatever the caller wrote")
		lowered := envelope("read")
		lowered.Request.Privacy = contract.PrivacyMemoryOff
		_, _ = c.Read(privacy.WithLevel(context.Background(), privacy.ZeroRetention), lowered)
		got, _ := privacyOf("/read")
		Expect(got).To(Equal(contract.PrivacyZeroRetention))
	})
})
