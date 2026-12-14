// SPDX-License-Identifier: MIT
package search_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/nostrface-search/internal/search"
	"github.com/mudler/LocalAI/core/services/addons/toolargs"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/modelsearch"
)

// hostBroker stands in for the add-on gateway: it binds the arguments to the
// schema of the manifest as the host does, then runs the real handler of the
// add-on, and returns the payload of its answer.
type hostBroker struct {
	rt  contract.Runtime
	def contract.ToolDefinition
	m   contract.ModelSearch
}

func (b hostBroker) Sources(context.Context, string) ([]modelsearch.AddonSource, error) {
	return []modelsearch.AddonSource{{AddonID: "nostrface-search", Tool: search.ToolSearch, Running: true, Search: b.m}}, nil
}

func (b hostBroker) Call(ctx context.Context, user, addonID, tool string, args json.RawMessage) (json.RawMessage, error) {
	_, bound, err := toolargs.BindDefinition(b.def, args)
	if err != nil {
		return nil, err
	}
	e := env(nil)
	e.Request.Arguments = bound
	e.Authority.Actor.UserID = user
	res, err := b.rt.Read(ctx, e)
	if err != nil {
		return nil, err
	}
	return res.Payload, nil
}

// The final check of the feature: the host's search, its enabled set and its
// row checks, with the add-on's own handler behind them, over a local fixture.
var _ = Describe("the add-on behind the host search", func() {
	It("binds the manifest filter and preserves the archive metadata", func() {
		raw, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		body := fixture()
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(body)
		}))
		DeferCleanup(site.Close)

		s := modelsearch.NewSearcher(modelsearch.Options{CacheTTL: -1})
		broker := hostBroker{rt: search.New(search.Options{BaseURL: site.URL}), def: m.Capabilities.ToolDefinitions[0], m: *m.Capabilities.ModelSearch}
		h := modelsearch.NewHost(s, broker, nil)
		ctx := context.Background()
		r := h.Search(ctx, "ann", modelsearch.Query{Text: "qwen", Format: modelsearch.FormatAny, Filters: map[string]map[string]string{"nostrface": {"min-seeders": "2"}}}, nil)
		Expect(r.Providers).To(ConsistOf(modelsearch.ProviderStatus{Name: "nostrface", Title: "NostrFace", OK: true, Count: 3}))
		Expect(r.Results).To(HaveLen(3))
		row := r.Results[0]
		Expect(row.Provider).To(Equal("nostrface"))
		Expect(row.ID).To(Equal("example/Qwen"))
		Expect(row.Title).To(Equal("Tiny chat"))
		Expect(row.SizeBytes).To(Equal(int64(5100000000)))
		Expect(row.Seeders).To(Equal(int64(7)))
		Expect(row.License).To(Equal("mit"))
		Expect(row.Tags).To(Equal([]string{"GGUF", "safetensors"}))
		Expect(row.Upstream).To(Equal("https://huggingface.co/example/Qwen"))
		Expect(row.Revision).To(Equal("abc123"))
		Expect(row.URL).To(Equal("https://nostrface.co/model/" + hashV1))
		Expect(row.URI).To(Equal(row.Magnet))
		Expect(row.Magnet).To(HavePrefix("magnet:?xt=urn:btih:" + hashV1))
		Expect(r.Sources[0].Filters[0].ID).To(Equal(search.FilterMinSeeders))

		gguf := h.Search(ctx, "ann", modelsearch.Query{Text: "qwen"}, nil)
		Expect(gguf.Providers[0].OK).To(BeTrue())
		Expect(gguf.Results).To(HaveLen(1))
		Expect(gguf.Results[0].ID).To(Equal("example/Qwen"))
	})
})
