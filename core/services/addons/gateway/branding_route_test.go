// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeBranding stands in for the layer manager of the owner.
type fakeBranding struct {
	view   brandlayer.View
	has    bool
	synced bool
}

func (f *fakeBranding) BrandingLayer() (brandlayer.View, bool) { return f.view, f.has }
func (f *fakeBranding) Synced() bool                           { return f.synced }

var brandingPNG = []byte("\x89PNG\r\n\x1a\nA")

func brandingView() brandlayer.View {
	return brandlayer.View{
		InstanceName: "Acme", InstanceTagline: "Hello", AccentLight: "#111111", AccentDark: "#222222",
		Assets: map[string]brandlayer.ViewAsset{
			"logo": {ContentType: "image/png", Version: "per-asset", Data: brandingPNG},
		},
	}
}

func brandingGet(client *http.Client, base, query string) (int, []byte) {
	resp, e := client.Get(base + "/addons/branding" + query)
	Expect(e).NotTo(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	body, e := io.ReadAll(resp.Body)
	Expect(e).NotTo(HaveOccurred())
	return resp.StatusCode, body
}

var _ = Describe("the branding route", func() {
	serve := func(src BrandingSource) *fixtureEnv {
		return carrierFixtureWith(RelayLimits{}, func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(&Gateway{Branding: src, Revalidate: func(context.Context, contract.Actor) error { return nil }})
			Expect(e).NotTo(HaveOccurred())
			return h
		})
	}

	It("serves the resolved layer to a pinned peer in the wire shape", func() {
		env := serve(&fakeBranding{view: brandingView(), has: true, synced: true})
		code, body := brandingGet(env.carriers["front-a"].client, env.server.URL, "")
		Expect(code).To(Equal(http.StatusOK))
		var got struct {
			Version string           `json:"version"`
			Present bool             `json:"present"`
			Layer   brandlayer.Layer `json:"layer"`
			Extra   map[string]any   `json:"-"`
		}
		Expect(json.Unmarshal(body, &got)).To(Succeed())
		Expect(got.Present).To(BeTrue())
		Expect(got.Version).To(Equal(brandlayer.ViewVersion(brandingView())))
		Expect(got.Layer).To(Equal(brandlayer.Layer{
			Name: "Acme", Tagline: "Hello", AccentLight: "#111111", AccentDark: "#222222",
			Assets: map[string]brandlayer.Asset{"logo": {MediaType: "image/png", Data: brandingPNG}},
		}))
		// The per-asset version is not sent, and the keys are the contract.
		var raw map[string]json.RawMessage
		Expect(json.Unmarshal(body, &raw)).To(Succeed())
		Expect(raw).To(HaveLen(3))
		Expect(string(body)).NotTo(ContainSubstring("per-asset"))
		var layer map[string]json.RawMessage
		Expect(json.Unmarshal(raw["layer"], &layer)).To(Succeed())
		Expect(layer).To(HaveKey("name"))
		Expect(layer).To(HaveKey("tagline"))
		Expect(layer).To(HaveKey("accentLight"))
		Expect(layer).To(HaveKey("accentDark"))
		Expect(layer).To(HaveKey("assets"))
	})

	It("answers unchanged when known is the current version", func() {
		env := serve(&fakeBranding{view: brandingView(), has: true, synced: true})
		v := brandlayer.ViewVersion(brandingView())
		code, body := brandingGet(env.carriers["front-a"].client, env.server.URL, "?known="+v)
		Expect(code).To(Equal(http.StatusOK))
		Expect(string(body)).To(MatchJSON(`{"unchanged":true}`))
		code, body = brandingGet(env.carriers["front-a"].client, env.server.URL, "?known=stale")
		Expect(code).To(Equal(http.StatusOK))
		Expect(string(body)).To(ContainSubstring(`"present":true`))
	})

	It("answers present false when no layer is in force", func() {
		env := serve(&fakeBranding{synced: true})
		code, body := brandingGet(env.carriers["front-a"].client, env.server.URL, "")
		Expect(code).To(Equal(http.StatusOK))
		Expect(string(body)).To(MatchJSON(`{"version":"` + brandlayer.ViewVersion(brandlayer.View{}) + `","present":false}`))
		// A known version of the empty view is unchanged too.
		code, body = brandingGet(env.carriers["front-a"].client, env.server.URL, "?known="+brandlayer.ViewVersion(brandlayer.View{}))
		Expect(code).To(Equal(http.StatusOK))
		Expect(string(body)).To(MatchJSON(`{"unchanged":true}`))
	})

	It("answers 503 before the first sync, never present false", func() {
		env := serve(&fakeBranding{view: brandingView(), has: false, synced: false})
		code, body := brandingGet(env.carriers["front-a"].client, env.server.URL, "")
		Expect(code).To(Equal(http.StatusServiceUnavailable))
		Expect(string(body)).NotTo(ContainSubstring("present"))
	})

	It("answers 503 for a layer file on disk until the journal synced", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "branding")
		held := func(string) string { return "k" }
		never := func(string) bool { return false }
		first := brandlayer.Open(dir, held, never, nil)
		Expect(first.Set("x", "k", brandlayer.Layer{Name: "Acme"})).To(Succeed())
		// A restart: the file is loaded, the journal is not known yet.
		m := brandlayer.Open(dir, func(string) string { return "" }, never, nil)
		env := serve(m)
		code, _ := brandingGet(env.carriers["front-a"].client, env.server.URL, "")
		Expect(code).To(Equal(http.StatusServiceUnavailable))
		m2 := brandlayer.Open(dir, held, never, nil)
		m2.Sync(map[string]managedcreds.Installed{"x": {Enabled: true, Key: "k"}})
		env2 := serve(m2)
		code, body := brandingGet(env2.carriers["front-a"].client, env2.server.URL, "")
		Expect(code).To(Equal(http.StatusOK))
		Expect(string(body)).To(ContainSubstring(`"name":"Acme"`))
	})

	It("refuses a peer that is not pinned", func() {
		env := serve(&fakeBranding{view: brandingView(), has: true, synced: true})
		stranger := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
			Certificates: []tls.Certificate{env.certs["stranger"]}, RootCAs: env.roots, MinVersion: tls.VersionTLS13,
		}}}
		DeferCleanup(stranger.CloseIdleConnections)
		code, body := brandingGet(stranger, env.server.URL, "")
		Expect(code).To(Equal(http.StatusForbidden))
		Expect(string(body)).NotTo(ContainSubstring("Acme"))
	})

	It("is unavailable on an owner without a layer manager", func() {
		env := serve(nil)
		code, _ := brandingGet(env.carriers["front-a"].client, env.server.URL, "")
		Expect(code).To(Equal(http.StatusServiceUnavailable))
	})

	It("carries no add-on ID, key or grant field", func() {
		env := serve(&fakeBranding{view: brandingView(), has: true, synced: true})
		_, body := brandingGet(env.carriers["front-a"].client, env.server.URL, "")
		for _, w := range []string{"addon", "key", "grant", "Key", "Addon"} {
			Expect(string(body)).NotTo(ContainSubstring(w))
		}
	})

	It("lists branding in the capabilities only with a layer manager", func() {
		Expect((&Gateway{Branding: &fakeBranding{}}).capabilities().Supports("branding")).To(BeTrue())
		Expect((&Gateway{}).capabilities().Supports("branding")).To(BeFalse())
	})

	Describe("the carrier call", func() {
		It("reads the answer the route gave, as the frontend parses it", func() {
			env := serve(&fakeBranding{view: brandingView(), has: true, synced: true})
			raw, e := env.carriers["front-a"].Branding(context.Background(), "")
			Expect(e).NotTo(HaveOccurred())
			got := brandlayer.NewRemote(func(context.Context, string) ([]byte, error) { return raw, nil })
			Expect(got.Refresh(context.Background())).To(Succeed())
			v, ok := got.BrandingLayer()
			Expect(ok).To(BeTrue())
			Expect(brandlayer.ViewVersion(v)).To(Equal(brandlayer.ViewVersion(brandingView())))
			raw, e = env.carriers["front-a"].Branding(context.Background(), brandlayer.ViewVersion(brandingView()))
			Expect(e).NotTo(HaveOccurred())
			Expect(string(raw)).To(MatchJSON(`{"unchanged":true}`))
		})

		It("answers unavailable for a 503", func() {
			env := serve(&fakeBranding{synced: false})
			_, e := env.carriers["front-a"].Branding(context.Background(), "")
			Expect(e).To(MatchError(ErrUnavailable))
		})

		It("says not served for a 404", func() {
			env := carrierFixtureWith(RelayLimits{}, func(c *Carrier) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/addons/audience" {
						h, _ := c.OwnerHandler(&Gateway{Revalidate: func(context.Context, contract.Actor) error { return nil }})
						h.ServeHTTP(w, r)
						return
					}
					http.NotFound(w, r)
				})
			})
			_, e := env.carriers["front-a"].Branding(context.Background(), "")
			Expect(e).To(MatchError(brandlayer.ErrNotServed))
		})
	})
})
