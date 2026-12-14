// SPDX-License-Identifier: MIT
package search_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"

	"github.com/mudler/LocalAI/addons/nostrface-search/internal/search"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const hashV1 = "0123456789abcdef0123456789abcdef01234567"
const hashV2 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func fixture() []byte {
	b, err := os.ReadFile("testdata/stats.json")
	Expect(err).NotTo(HaveOccurred())
	return b
}

func env(args map[string]any) contract.Envelope {
	return contract.Envelope{Request: contract.Request{AddonID: "nostrface-search", OperationID: "op-1", Action: "read", Arguments: protocol.Payload(args)}}
}

type response struct {
	Results []search.Row `json:"results"`
	Error   string       `json:"error"`
}

var _ = Describe("NostrFace search", func() {
	var calls atomic.Int32
	var rt contract.Runtime
	serve := func(status int, body []byte) {
		calls.Store(0)
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Method != "GET" || r.RequestURI != "/api/stats.json" || r.Header.Get("Accept") != "application/json" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write(body)
		}))
		DeferCleanup(site.Close)
		rt = search.New(search.Options{BaseURL: site.URL})
	}
	read := func(args map[string]any) response {
		args["tool"] = "search"
		result, err := rt.Read(context.Background(), env(args))
		Expect(err).NotTo(HaveOccurred())
		var out response
		Expect(json.Unmarshal(result.Payload, &out)).To(Succeed())
		return out
	}

	It("matches IDs and titles locally across models and datasets in a single request", func() {
		serve(200, fixture())
		out := read(map[string]any{"q": " QwEn ", "format": "any"})
		Expect(out.Error).To(BeEmpty())
		Expect(calls.Load()).To(Equal(int32(1)))
		Expect(out.Results).To(HaveLen(4))
		Expect(out.Results[0].Title).To(Equal("example/Qwen-small"))
		Expect(out.Results[0].Magnet).NotTo(ContainSubstring("btmh"))
		Expect(out.Results[2].ID).To(Equal("example/chat"))
		Expect(out.Results[3].Tags).To(Equal([]string{"parquet", "dataset"}))
	})
	It("accepts a SHA-256 multihash without repeating its prefix", func() {
		serve(200, []byte(strings.Replace(string(fixture()), hashV2, "1220"+hashV2, 1)))
		out := read(map[string]any{"q": "tiny"})
		Expect(out.Results).To(HaveLen(1))
		Expect(out.Results[0].Magnet).To(ContainSubstring("urn:btmh:1220" + hashV2 + "&"))
	})
	It("applies format and seeder filters before the limit and emits hybrid magnets", func() {
		serve(200, fixture())
		for _, args := range []map[string]any{
			{"q": "qwen", "limit": 1, "filters": map[string]any{"min-seeders": 2}},
			{"q": "qwen", "limit": 1, "format": "gguf"},
		} {
			out := read(args)
			Expect(out.Results).To(HaveLen(1))
			link, err := url.Parse(out.Results[0].Magnet)
			Expect(err).NotTo(HaveOccurred())
			Expect(link.Scheme).To(Equal("magnet"))
			Expect(link.Query()["xt"]).To(Equal([]string{"urn:btih:" + hashV1, "urn:btmh:1220" + hashV2}))
			Expect(link.Query().Get("dn")).To(Equal("example/Qwen"))
			Expect(link.Query()["tr"]).To(HaveLen(2))
		}
	})
	It("ignores malformed archives and rejects extra magnet parameters embedded in hashes", func() {
		serve(200, []byte(`{"archives":[{"type":"model","modelId":"org/chat","infoHashHex":"`+hashV1+`&tr=x"},{"seeders":"many"},{"type":"model","modelId":"ok/chat","infoHashHex":"`+hashV1+`","infoHashV2":"bad&tr=x","upstream":"javascript:void(0)"}]}`))
		out := read(map[string]any{"q": "chat"})
		Expect(out.Results).To(HaveLen(1))
		Expect(out.Results[0].ID).To(Equal("ok/chat"))
		Expect(out.Results[0].Magnet).NotTo(ContainSubstring("tr=x"))
		Expect(out.Results[0].Upstream).To(BeEmpty())
	})
	It("makes no request for blank queries or invalid filters", func() {
		serve(200, fixture())
		Expect(read(map[string]any{"q": " "}).Results).To(BeEmpty())
		for _, f := range []map[string]any{{"foo": 1}, {"min-seeders": -1}, {"min-seeders": 0.5}, {"min-seeders": "two"}, {"min-seeders": 101}} {
			_, err := rt.Read(context.Background(), env(map[string]any{"tool": "search", "q": "a", "filters": f}))
			Expect(err).To(MatchError(protocol.ErrBadRequest))
		}
		Expect(calls.Load()).To(BeZero())
	})
	It("distinguishes no matches from invalid, oversized and failed responses", func() {
		serve(200, fixture())
		out := read(map[string]any{"q": "nonexistent"})
		Expect(out.Results).To(Equal([]search.Row{}))
		Expect(out.Error).To(BeEmpty())
		for _, failure := range []struct {
			status int
			body   string
		}{{200, "{"}, {200, `{"topArchives":[]}`}, {200, strings.Repeat("x", 8<<20+1)}, {503, "private details"}} {
			serve(failure.status, []byte(failure.body))
			out = read(map[string]any{"q": "x"})
			Expect(out.Error).To(ContainSubstring("NostrFace"))
			Expect(out.Error).NotTo(ContainSubstring("private details"))
			Expect(out.Results).To(BeEmpty())
		}
	})
	It("propagates cancellation", func() {
		serve(200, fixture())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := rt.Read(ctx, env(map[string]any{"tool": "search", "q": "tiny"}))
		Expect(err).To(MatchError(context.Canceled))
	})
})
