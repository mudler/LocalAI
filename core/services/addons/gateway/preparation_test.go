// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Echo the actual arguments delivered through admission, not the public request.
type indexPreparationClient struct{ actingClient }

func (c *indexPreparationClient) Act(ctx context.Context, e contract.Envelope) (contract.Result, error) {
	if err := e.Validate(time.Now(), contract.DefaultLimits()); err != nil {
		return contract.Result{}, err
	}
	c.acts.Add(1)
	return contract.Result{Payload: e.Request.Arguments}, nil
}

var _ = Describe("Owner-authorized resource preparation", func() {
	It("persists a search-index default and dispatches only its declared action through the owner", func() {
		ctx := context.Background()
		raw, err := os.ReadFile("../../../../tests/addons/fixtures/contracts/search-preparation.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		d := m.Capabilities.ToolDefinitions[0]
		policyPath := filepath.Join(GinkgoT().TempDir(), "owner.json")
		store, err := hostsettings.Open(policyPath, &hostsettings.Migration{Mode: hostsettings.Standalone, Source: "owner", Version: "1", Candidates: []hostsettings.Policy{{}}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(store.Close()).To(Succeed()) })
		client := &indexPreparationClient{}
		admin := contract.Actor{UserID: "admin", CredentialID: "cred-admin", Mode: "named-user"}
		user := contract.Actor{UserID: "user", CredentialID: "cred-user", Mode: "named-user"}
		owner := &Gateway{HostSettings: store, Revalidate: func(context.Context, contract.Actor) error { return nil }, HostSettingsAdmin: func(_ context.Context, a contract.Actor) error {
			if a != admin {
				return ErrForbidden
			}
			return nil
		}, Admission: &addonAdmitted{}, Runtime: currentFixture{client}, Tools: capSet{toolSet: toolSet{gen: 1, tools: map[string][]string{m.ID: m.Capabilities.Tools}}, defs: m.Capabilities.ToolDefinitions, actions: true}}
		_, carrier := settingsCarrier(GinkgoT(), owner)
		front := &Gateway{Forward: carrier, Revalidate: owner.Revalidate}
		req := contract.Request{AddonID: m.ID, Generation: 1, Action: ActionPrepareResource, OperationID: "warm", Arguments: json.RawMessage(`{"kind":"search-index","key":"products"}`)}
		Expect(store.PreparationHint(ctx, m, *d.Preparation)).To(BeNil())
		_, err = front.Dispatch(ctx, admin, req)
		Expect(err).To(MatchError(ErrForbidden))
		entries := []hostsettings.PreparationDefault{{Addon: m.ID, Kind: "search-index", Key: "products"}}
		patch := hostsettings.Patch{PreparationDefaults: &entries}
		_, err = front.UpdateHostSettings(ctx, user, patch, 1, "unauthorized")
		Expect(err).To(MatchError(ErrForbidden))
		_, err = front.UpdateHostSettings(ctx, admin, patch, 1, "opt-in")
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Close()).To(Succeed())
		store, err = hostsettings.Open(policyPath, nil)
		Expect(err).NotTo(HaveOccurred())
		owner.HostSettings = store
		Expect(store.PreparationHint(ctx, m, *d.Preparation)).To(Equal(&contract.PreparationHint{Kind: "search-index", Default: "products", Eligible: []string{"products"}}))
		_, err = front.Dispatch(ctx, user, req)
		Expect(err).To(MatchError(ErrForbidden))
		other := req
		other.Arguments = json.RawMessage(`{"kind":"search-index","key":"articles"}`)
		_, err = front.Dispatch(ctx, admin, other)
		Expect(err).To(MatchError(ErrForbidden))
		other = req
		other.Generation++
		_, err = front.Dispatch(ctx, admin, other)
		Expect(err).To(MatchError(ErrForbidden))
		Expect(client.acts.Load()).To(BeZero())
		out, err := front.Dispatch(ctx, admin, req)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Payload).To(MatchJSON(`{"tool":"build-index","key":"products"}`))
		entries[0].Key = "undeclared"
		_, err = front.UpdateHostSettings(ctx, admin, patch, 2, "change-default")
		Expect(err).NotTo(HaveOccurred())
		Expect(store.PreparationHint(ctx, m, *d.Preparation)).To(BeNil())
		req.Arguments = json.RawMessage(`{"kind":"search-index","key":"undeclared"}`)
		_, err = front.Dispatch(ctx, admin, req)
		Expect(err).To(MatchError(ErrForbidden))
		Expect(client.acts.Load()).To(Equal(int32(1)))
		entries[0].Kind = "execution-image"
		_, err = front.UpdateHostSettings(ctx, admin, patch, 3, "bypass")
		Expect(err).To(MatchError(hostsettings.ErrInvalid))
	})
})
