package application

import (
	"context"
	"os"
	"path/filepath"

	sqlite "github.com/glebarez/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
)

// Two frontends that share a data path share identity.key, so they would run
// one peer ID. In distributed mode the second one must refuse to run P2P and
// say why.
var _ = Describe("P2P identity of frontends", func() {
	It("refuses to run a peer identity that another frontend runs", func() {
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		// The P2P host may still write below the data path while it stops.
		data, err := os.MkdirTemp("", "p2p-shared-data-*")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(data) })

		start := func() *Application {
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			dir := GinkgoT().TempDir()
			st, err := system.GetSystemState(
				system.WithModelPath(filepath.Join(dir, "models")),
				system.WithBackendPath(filepath.Join(dir, "backends")),
			)
			Expect(err).ToNot(HaveOccurred())
			app, err := New(config.WithContext(ctx), config.WithSystemState(st), config.WithDataPath(data))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(app.Shutdown)
			app.p2p().identityLockDB = func() *gorm.DB { return db }
			cfg := app.ApplicationConfig()
			cfg.P2P.Mode = string(config.P2PModeConnect)
			cfg.P2P.DisablePublicDHT = true
			cfg.P2P.DisableMDNS = true
			return app
		}
		a, b := start(), start()

		Expect(a.RestartP2PNet()).To(Succeed())
		err = b.RestartP2PNet()
		Expect(err).To(MatchError(ContainSubstring("another frontend already runs peer")))
		status, err := b.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(status.Running).To(BeFalse())
		Expect(status.Error).To(ContainSubstring("--p2p-identity"))

		// Once A stops, B can run the identity.
		a.StopP2PNet()
		Expect(b.RestartP2PNet()).To(Succeed())
	})
})
