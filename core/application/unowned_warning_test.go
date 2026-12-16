// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// #12665: a server that turns auth on finds the collections made while it was
// off in the root area, where no account can reach them unless a legacy owner
// is set. The start-up warning counts them.
var _ = Describe("start-up warning for collections of no owner", func() {
	boot := func(opts ...config.AppOption) *Application {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		sys, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()), system.WithBackendPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		base := []config.AppOption{config.WithContext(ctx), config.WithSystemState(sys), config.DisableMetricsEndpoint,
			config.WithDisableStats(true), config.WithDataPath(GinkgoT().TempDir())}
		app, err := New(append(base, opts...)...)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = app.Shutdown() })
		app.StartCollections()
		Expect(app.CollectionsService()).NotTo(BeNil())
		Expect(app.CollectionsService().CreateForUser("", "old-docs")).To(Succeed())
		return app
	}
	withAuth := func(extra ...config.AppOption) []config.AppOption {
		return append([]config.AppOption{config.WithAuthEnabled(true),
			config.WithAuthDatabaseURL(filepath.Join(GinkgoT().TempDir(), "auth.db")),
			config.WithAuthAPIKeyHMACSecret("unowned-warning-secret")}, extra...)
	}

	It("counts the root collections when auth is on and no legacy owner is set", func() {
		Expect(boot(withAuth()...).warnUnownedCollections()).To(Equal(1))
	})

	It("counts none when a legacy owner keeps them", func() {
		app := boot(withAuth(config.WithAuthLegacyOwnerEmail("owner@example.com"))...)
		Expect(app.warnUnownedCollections()).To(BeZero())
	})

	It("counts none when auth is off: the root area is everyone's", func() {
		Expect(boot().warnUnownedCollections()).To(BeZero())
	})
})
