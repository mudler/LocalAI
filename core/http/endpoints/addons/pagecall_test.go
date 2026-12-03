// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// seenClient keeps whether the host called the add-on as for a page request,
// which is what the runtime client records for the host operation channel.
type seenClient struct {
	contract.Runtime
	page *bool
}

func (s seenClient) Read(ctx context.Context, _ contract.Envelope) (contract.Result, error) {
	*s.page = hostops.PageCallOf(ctx)
	return contract.Result{Payload: []byte(`"served"`)}, nil
}

type seenRuntime struct{ client seenClient }

func (s seenRuntime) Runtime(context.Context, string) (addonruntime.Instance, error) {
	return addonruntime.Instance{Generation: 1, Incarnation: "current", Client: s.client}, nil
}

var _ = Describe("the page mark of an add-on call", func() {
	It("is set for a browser tab's fetch and for nothing else", func() {
		store, err := policy.OpenStore(filepath.Join(GinkgoT().TempDir(), "policy"), policy.ModeLocalOwner)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = store.Close() })
		revalidate := auth.AddonRevalidate(nil, auth.AddonModeLocalOwner)
		p := policy.New(store, policy.Options{Revalidate: revalidate, CreateAuthority: func(context.Context, contract.Actor, string) error { return nil }})
		owner := contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: "local-owner"}
		key, err := p.Register(context.Background(), owner, "sample")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Commit(context.Background(), owner, key)).To(Succeed())
		var page bool
		provider := p.Gateway()
		g := &gateway.Gateway{Runtime: seenRuntime{seenClient{page: &page}}, Revalidate: revalidate, Admission: provider, Resolver: provider}
		e := echo.New()
		e.Use(auth.Middleware(nil, &config.ApplicationConfig{}))
		e.POST("/api/addons/dispatch", Dispatch(g, nil, WithOwnership(auth.AddonModeLocalOwner)))

		marked := func(headers map[string]string) bool {
			page = false
			body := `{"addonId":"sample","resourceId":"` + key.ResourceID + `","operationId":"op","generation":1,"action":"read","arguments":{}}`
			r := httptest.NewRequest(http.MethodPost, "/api/addons/dispatch", bytes.NewBufferString(body))
			r.Header.Set("Content-Type", "application/json")
			for k, v := range headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			Expect(w.Code).To(Equal(200), w.Body.String())
			return page
		}
		tab := map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty"}
		Expect(marked(tab)).To(BeTrue())
		Expect(marked(nil)).To(BeFalse(), "a script or an in-process caller")
		for name, value := range map[string]string{"Authorization": "Bearer k", "X-Api-Key": "k", "Sec-Fetch-Site": "cross-site"} {
			headers := map[string]string{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty", "Sec-Fetch-Site": "same-origin", name: value}
			Expect(marked(headers)).To(BeFalse(), name)
		}
	})
})
