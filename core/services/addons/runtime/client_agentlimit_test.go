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

var _ = Describe("Agent limit of an add-on call", func() {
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
	limit := &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "read"}}}
	ctx := contract.WithAgentLimit(context.Background(), limit)
	const wireLimit = `{"resources":[{"resourceId":"r1","mode":"read"}]}`

	It("sends the limit to an add-on of level 33 on a read and a preview", func() {
		c, sent := recording(contract.AgentScopeFeatureLevel)
		_, _ = c.Read(ctx, envelope("read"))
		_, _ = c.Preview(ctx, envelope("preview"))
		for _, path := range []string{"/read", "/preview"} {
			Expect(sent(path)).To(HaveKey("agentLimit"), path)
			Expect(string(sent(path)["agentLimit"])).To(Equal(wireLimit), path)
		}
	})
	It("sends no field to an add-on of level 31", func() {
		c, sent := recording(contract.AgentScopeFeatureLevel - 1)
		_, _ = c.Read(ctx, envelope("read"))
		Expect(sent("/read")).NotTo(BeNil())
		Expect(sent("/read")).NotTo(HaveKey("agentLimit"))
	})
	It("sends nothing without a limit, and nothing on the apply that follows a confirmation", func() {
		c, sent := recording(contract.AgentScopeFeatureLevel)
		_, _ = c.Read(context.Background(), envelope("read"))
		Expect(sent("/read")).NotTo(HaveKey("agentLimit"))
		_, _ = c.Apply(ctx, envelope("apply"), contract.Revision{Schema: 1})
		Expect(sent("/apply")).NotTo(HaveKey("agentLimit"))
	})
	It("drops a limit that a caller put in the request", func() {
		c, sent := recording(contract.AgentScopeFeatureLevel)
		v := envelope("read")
		v.Request.AgentLimit = &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r9", Mode: "write"}}}
		_, _ = c.Read(context.Background(), v)
		Expect(sent("/read")).NotTo(HaveKey("agentLimit"))
		_, _ = c.Read(ctx, v)
		Expect(string(sent("/read")["agentLimit"])).To(Equal(wireLimit))
	})
	It("refuses to send an invalid limit", func() {
		c, sent := recording(contract.AgentScopeFeatureLevel)
		bad := contract.WithAgentLimit(context.Background(), &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "x y", Mode: "read"}}})
		_, _ = c.Read(bad, envelope("read"))
		Expect(sent("/read")).NotTo(HaveKey("agentLimit"))
	})
})
