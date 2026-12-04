package application

import (
	"context"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the triggers on a process that does not own the add-ons", func() {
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
