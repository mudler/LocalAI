// SPDX-License-Identifier: MIT
package worker

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/alecthomas/kong"
	"github.com/mudler/LocalAI/core/services/reclaim"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Worker storage reclaim of staged output files", func() {
	var dir string

	touch := func(name string, age time.Duration) string {
		path := filepath.Join(dir, name)
		Expect(os.WriteFile(path, []byte("output"), 0o600)).To(Succeed())
		when := time.Now().Add(-age)
		Expect(os.Chtimes(path, when, when)).To(Succeed())
		return path
	}

	BeforeEach(func() { dir = canonicalWorkerTempDir() })

	Describe("the staging enforcer", func() {
		It("deletes an old output file and keeps a fresh one and other files", func() {
			old := touch("localai-output-old.tmp", 48*time.Hour)
			fresh := touch("localai-output-fresh.tmp", time.Minute)
			other := touch("model.gguf", 48*time.Hour)

			cfg := Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "1h"}
			enf := cfg.newStagingEnforcer([]string{dir})
			Expect(enf.Registered()).To(Equal([]reclaim.Category{reclaim.CategoryStaging}))

			res, err := enf.Reclaim(context.Background(), reclaim.CategoryStaging, 0)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Deleted).To(HaveLen(1))
			Expect(old).ToNot(BeAnExistingFile())
			Expect(fresh).To(BeAnExistingFile())
			Expect(other).To(BeAnExistingFile())
		})

		It("does not start when the staging directory holds the models", func() {
			models := filepath.Join(dir, "models")
			Expect(os.MkdirAll(models, 0o755)).To(Succeed())
			old := filepath.Join(models, "localai-output-old.tmp")
			Expect(os.WriteFile(old, []byte("x"), 0o600)).To(Succeed())
			when := time.Now().Add(-48 * time.Hour)
			Expect(os.Chtimes(old, when, when)).To(Succeed())

			cfg := Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "1h", ReclaimInterval: 10 * time.Second, ModelsPath: models}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stop := cfg.startStagingReclaim(ctx, []string{models})
			defer stop()
			Consistently(func() bool { _, err := os.Stat(old); return err == nil }, "300ms", "50ms").Should(BeTrue())

			cfg.ModelsPath = dir + "-models"
			Expect(cfg.stagingDirsOverlap([]string{dir})).To(Succeed())
			cfg.ModelsPath = models
			Expect(cfg.stagingDirsOverlap([]string{dir})).To(HaveOccurred())
		})

		It("deletes nothing when the category is not switched on", func() {
			old := touch("localai-output-old.tmp", 48*time.Hour)
			enf := Config{}.newStagingEnforcer([]string{dir})
			_, err := enf.Reclaim(context.Background(), reclaim.CategoryStaging, 0)
			Expect(err).ToNot(HaveOccurred())
			Expect(old).To(BeAnExistingFile())
		})

		It("runs in the background until it is stopped", func() {
			old := touch("localai-output-old.tmp", 48*time.Hour)
			cfg := Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "1h", ReclaimInterval: reclaim.MinInterval}
			// The loop checks after one interval, so call a round by hand
			// and check that start and stop return.
			stop := cfg.startStagingReclaim(context.Background(), []string{dir})
			stop()
			enf := cfg.newStagingEnforcer([]string{dir})
			enf.RunOnce(context.Background())
			Expect(old).ToNot(BeAnExistingFile())
		})

		It("starts nothing when it is not switched on", func() {
			stop := Config{}.startStagingReclaim(context.Background(), []string{dir})
			Expect(stop).ToNot(BeNil())
			stop()
		})
	})

	Describe("the time of the sweep of stale output files", func() {
		sweep := func(cfg Config) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// The first pass runs before the call returns.
			StartOutputTempCleanup(ctx, []string{dir}, cfg.outputSweepTTL(), 0)
		}

		It("takes the staging time to live when reclaim is on", func() {
			twoHours := touch("localai-output-2h.tmp", 2*time.Hour)
			Expect(Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "1h"}.outputSweepTTL()).To(Equal(time.Hour))
			sweep(Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "1h"})
			Expect(twoHours).ToNot(BeAnExistingFile())
		})

		It("keeps the default of 6 hours when reclaim is off", func() {
			twoHours := touch("localai-output-2h.tmp", 2*time.Hour)
			sevenHours := touch("localai-output-7h.tmp", 7*time.Hour)
			Expect(Config{ReclaimStagingTTL: "1h"}.outputSweepTTL()).To(BeZero())
			sweep(Config{ReclaimStagingTTL: "1h"})
			Expect(twoHours).To(BeAnExistingFile())
			Expect(sevenHours).ToNot(BeAnExistingFile())
		})

		It("never sweeps a file younger than the grace period", func() {
			Expect(sweepAge(time.Second)).To(Equal(10 * time.Minute))
			Expect(sweepAge(time.Hour)).To(Equal(time.Hour))
			Expect(sweepAge(0)).To(BeZero())
		})

		It("refuses a time to live below the floor at start", func() {
			Expect(Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "1ns"}.validateReclaim()).To(MatchError(ContainSubstring("at least")))
		})

		It("keeps the default of 6 hours when reclaim is on with the default time to live", func() {
			Expect(Config{ReclaimStagingEnabled: true}.outputSweepTTL()).To(Equal(6 * time.Hour))
		})

		It("keeps the default of 6 hours when the time to live is switched off", func() {
			Expect(Config{ReclaimStagingEnabled: true, ReclaimStagingTTL: "0"}.outputSweepTTL()).To(BeZero())
		})
	})

	Describe("flags and environment", func() {
		parse := func(args ...string) (Config, error) {
			cfg := Config{}
			parser, err := kong.New(&cfg, kong.Vars{"backendssystempath": "/var/lib/local-ai/backends", "basepath": GinkgoT().TempDir(), "galleries": "[]", "backends": "[]"})
			Expect(err).NotTo(HaveOccurred())
			_, err = parser.Parse(append([]string{"--register-to=http://example.invalid:8080"}, args...))
			return cfg, err
		}

		It("is off by default", func() {
			cfg, err := parse()
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.ReclaimStagingEnabled).To(BeFalse())
			Expect(cfg.ReclaimInterval).To(Equal(10 * time.Minute))
			Expect(cfg.validateReclaim()).To(Succeed())
		})

		It("reads the flags", func() {
			cfg, err := parse("--reclaim-staging-enabled", "--reclaim-staging-ttl=1h", "--reclaim-staging-max-size=10GB",
				"--reclaim-staging-min-free=15%", "--reclaim-staging-policy=lru", "--reclaim-interval=30s")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.reclaimSettings()).To(Equal(reclaim.Settings{Enabled: true, MaxSize: "10GB", MinFree: "15%", TTL: "1h", Policy: "lru"}))
			Expect(cfg.ReclaimInterval).To(Equal(30 * time.Second))
			Expect(cfg.validateReclaim()).To(Succeed())
		})

		It("reads the environment variables", func() {
			GinkgoT().Setenv("LOCALAI_RECLAIM_STAGING_ENABLED", "true")
			GinkgoT().Setenv("LOCALAI_RECLAIM_STAGING_TTL", "90m")
			GinkgoT().Setenv("LOCALAI_RECLAIM_STAGING_MAX_SIZE", "500MiB")
			GinkgoT().Setenv("LOCALAI_RECLAIM_STAGING_MIN_FREE", "5GB")
			GinkgoT().Setenv("LOCALAI_RECLAIM_STAGING_POLICY", "lru")
			GinkgoT().Setenv("LOCALAI_RECLAIM_INTERVAL", "1m")
			cfg, err := parse()
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.reclaimSettings()).To(Equal(reclaim.Settings{Enabled: true, MaxSize: "500MiB", MinFree: "5GB", TTL: "90m", Policy: "lru"}))
			Expect(cfg.ReclaimInterval).To(Equal(time.Minute))
		})

		DescribeTable("refuses a bad value and names the setting", func(args []string, want string) {
			cfg, err := parse(args...)
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.validateReclaim()).To(MatchError(ContainSubstring(want)))
		},
			Entry("interval too short", []string{"--reclaim-interval=1s"}, "reclaim_interval"),
			Entry("bad size", []string{"--reclaim-staging-max-size=lots"}, "max_size"),
			Entry("bad min free", []string{"--reclaim-staging-min-free=150%"}, "min_free"),
			Entry("bad ttl", []string{"--reclaim-staging-ttl=soon"}, "ttl"),
			Entry("bad policy", []string{"--reclaim-staging-policy=random"}, "policy"),
		)

		It("refuses a bad value of a category that is switched off", func() {
			// The same rule as the frontend: a typo is an error at start.
			cfg, err := parse("--reclaim-staging-ttl=soon")
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.validateReclaim()).To(HaveOccurred())
		})
	})
})
