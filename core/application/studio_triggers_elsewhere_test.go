package application

import (
	"context"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the triggers on a process that does not own the add-ons", func() {
	It("uses the named chat actor and does not expose sources to a refused account", func() {
		var seen contract.Actor
		app := &Application{applicationConfig: &config.ApplicationConfig{Addons: config.AddonConfig{Enabled: true, OwnershipMode: auth.AddonModeNamedUser}}, addonGateway: &gateway.Gateway{Revalidate: func(_ context.Context, a contract.Actor) error { seen = a; return gateway.ErrForbidden }}}
		ids, err := app.triggerAddonAccess(context.Background(), "denied")
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(BeEmpty())
		Expect(seen).To(Equal(contract.Actor{UserID: "denied", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}))
		app.addonGateway.Revalidate = func(context.Context, contract.Actor) error { return gateway.ErrUnavailable }
		_, err = app.triggerAddonAccess(context.Background(), "denied")
		Expect(err).To(MatchError(gateway.ErrUnavailable))
	})

	It("says that the add-ons run elsewhere", func() {
		ctx := context.Background()
		m, err := addons.NewManager(ctx, addons.OwnerConfig{InstanceID: "b", OwnerID: "a", OwnerAddress: "https://owner.example", StorageID: "s"}, catalog.Catalog{}, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		a := &Application{addonManager: m}

		_, err = a.automationCatalog(ctx)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = a.watchSources(ctx)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = a.pollAddonEvents(ctx, "notes", contract.EventsRequest{Type: "x"})
		Expect(err).To(MatchError(studio.ErrAddonsElsewhere))
	})
})
