package application

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/reclaim"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Storage reclaim of generated files", func() {
	var (
		dir string
		ctx context.Context
	)

	newApp := func(generated string, distributed bool) *Application {
		cfg := config.NewApplicationConfig(
			config.WithContext(ctx),
			config.WithGeneratedContentDir(generated),
			config.WithReclaim(config.ReclaimConfig{
				Outputs: reclaim.Settings{Enabled: true, TTL: "1h"},
			}),
		)
		app := &Application{
			applicationConfig: cfg,
			reclaimer:         reclaim.NewEnforcer(cfg.ReclaimSettingsSource()),
		}
		if distributed {
			app.distributed = &DistributedServices{}
		}
		app.startStorageReclaim()
		DeferCleanup(app.reclaimer.Stop)
		return app
	}

	write := func(path string, age time.Duration) {
		Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(Succeed())
		Expect(os.WriteFile(path, []byte("data"), 0o600)).To(Succeed())
		when := time.Now().Add(-age)
		Expect(os.Chtimes(path, when, when)).To(Succeed())
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		ctx = context.Background()
	})

	It("registers the outputs collector over the generated content directory", func() {
		app := newApp(dir, false)
		Expect(app.Reclaimer().Registered()).To(ContainElement(reclaim.CategoryOutputs))
	})

	It("deletes an old generated file and keeps a fresh one", func() {
		old := filepath.Join(dir, "images", "old.png")
		fresh := filepath.Join(dir, "audio", "fresh.wav")
		write(old, 48*time.Hour)
		write(fresh, time.Minute)

		app := newApp(dir, false)
		res, err := app.Reclaimer().Reclaim(ctx, reclaim.CategoryOutputs, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Deleted).To(HaveLen(1))
		Expect(old).ToNot(BeAnExistingFile())
		Expect(fresh).To(BeAnExistingFile())
	})

	It("keeps the outputs collector in distributed mode", func() {
		app := newApp(dir, true)
		Expect(app.Reclaimer().Registered()).To(ContainElement(reclaim.CategoryOutputs))
		Expect(app.Reclaimer().Registered()).ToNot(ContainElement(reclaim.CategoryModels))
	})

	It("registers nothing for outputs when there is no generated content directory", func() {
		app := newApp("", false)
		Expect(app.Reclaimer().Registered()).ToNot(ContainElement(reclaim.CategoryOutputs))
	})
})
