// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("automation discovery", func() {
	It("reads enabled declarations locally and through the pinned owner, never from a frontend fallback", func() {
		ctx := context.Background()
		actor := contract.Actor{UserID: "admin", CredentialID: "key:admin", Mode: "named-user"}
		var manifest contract.Manifest
		Expect(json.Unmarshal([]byte(uiManifest), &manifest)).To(Succeed())
		manifest.FeatureLevel = 12
		caps := &manifest.Capabilities
		caps.Events = []contract.EventDeclaration{{Type: "sample.item.created", Lifecycle: contract.EventCreated, Key: "item.id", Title: "item.name", Label: contract.Localized{ByLanguage: map[string]string{"en": "Item added", "it": "Elemento aggiunto"}}}}
		schema := json.RawMessage(`{"type":"object","additionalProperties":false}`)
		caps.Tools = []string{"summary", "status"}
		caps.ToolDefinitions = []contract.ToolDefinition{{Name: "summary", Description: "Read a summary", Kind: "read", InputSchema: schema}, {Name: "status", Description: "Read status", Kind: "read", UIOnly: true, InputSchema: schema}}
		raw, err := json.Marshal(manifest)
		Expect(err).NotTo(HaveOccurred())
		m := ownerManagerPackage(actor, true, string(raw), nil, 1)
		owner := &Gateway{Manager: m, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		server, carriers := carrierFixture(func(c *Carrier) http.Handler {
			h, err := c.OwnerHandler(owner)
			Expect(err).NotTo(HaveOccurred())
			// Even on the internal listener the route requires a pinned peer.
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, automationSourcesPath, nil))
			Expect(w.Code).To(Equal(http.StatusForbidden))
			return h
		})
		front := &Gateway{Forward: carriers["front-a"], Manager: ownerManager(actor, false)}
		_, err = m.Submit(ctx, actor, addons.LifecycleCommand{AddonID: "sample", OperationID: "on", Action: "enable"})
		Expect(err).NotTo(HaveOccurred())
		for _, d := range []Discovery{owner, front} {
			got, err := d.AutomationSources(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			Expect(got[0].AddonID).To(Equal("sample"))
			Expect(got[0].Events).To(Equal(caps.Events))
			Expect(got[0].Tools).To(Equal(caps.ToolDefinitions[:1]))
		}
		_, err = m.Submit(ctx, actor, addons.LifecycleCommand{AddonID: "sample", OperationID: "off", Action: "disable"})
		Expect(err).NotTo(HaveOccurred())
		for _, d := range []Discovery{owner, front} {
			sources, err := d.AutomationSources(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(sources).To(BeEmpty())
		}
		Expect(m.Close()).To(Succeed())
		_, err = owner.AutomationSources(ctx)
		Expect(err).To(MatchError(addons.ErrNotOwner))
		Expect(err).To(MatchError(ErrUnavailable))
		_, err = front.AutomationSources(ctx)
		Expect(err).To(MatchError(ErrUnavailable))
		server.Close()
		_, err = front.AutomationSources(ctx)
		Expect(err).To(MatchError(ErrUnavailable))
		_, err = (&Gateway{}).AutomationSources(ctx)
		Expect(err).To(MatchError(ErrUnavailable))
	})
})
