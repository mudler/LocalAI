package application

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/gateway/carriertest"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the delegation of a run on a frontend of the add-on owner", func() {
	It("follows the agent's tools as on the owner, and keeps tool.call", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		DeferCleanup(func() {
			_ = filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
				if err == nil && i.IsDir() {
					_ = os.Chmod(p, 0700)
				}
				return nil
			})
		})
		admin := contract.Actor{UserID: "admin", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
		manager, err := carriertest.OwnerManager(ctx, dir, admin, "runner", carriertest.FollowingAddon)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(manager.Close)
		net, err := carriertest.New(func() *gateway.Gateway {
			return &gateway.Gateway{Manager: manager, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(net.Close)

		// The frontend has a manager that owns nothing.
		elsewhere, err := addons.NewManager(ctx, addons.OwnerConfig{InstanceID: carriertest.FrontA, OwnerID: carriertest.Owner, OwnerAddress: "https://owner.example", StorageID: "s"}, catalog.Catalog{}, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(elsewhere.Close)
		front := &Application{applicationConfig: &config.ApplicationConfig{DataPath: GinkgoT().TempDir()}, addonManager: elsewhere, addonGateway: net.Frontend(carriertest.FrontA)}
		store, err := front.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		d, err := store.SetAgents(ctx, "u1", "runner", []delegations.DelegatedAgent{{Agent: "ag1", Mode: delegations.ModeInherit, RunToolsSince: 1,
			Excluded: []delegations.ExcludedTool{{Name: "send_email", ID: "connector:old/send_email"}},
			Tools:    []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "s"}}}}, time.Now())
		Expect(err).NotTo(HaveOccurred())

		pol, ok, err := front.addonRunPolicy(ctx, "u1", d.ID, "ag1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(pol.Inherit).To(BeTrue())
		// The connector was deleted and added again, under another title.
		Expect(delegations.Excludes(pol.Excluded, delegations.ToolRef{Name: "work__send_email", ID: "connector:new/send_email"},
			map[string]bool{"connector:new/send_email": true})).To(BeTrue())
		// The list of tool.call.
		Expect(pol.Tools).To(Equal([]studio.AddonRunTool{{Name: "web_search", Source: "host", Hash: "s"}}))
	})
})
