package config_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/reclaim"
)

var _ = Describe("storage reclaim settings", func() {
	It("is off by default and reports the defaults of each category", func() {
		s := config.NewApplicationConfig().ToRuntimeSettings()
		Expect(*s.ReclaimInterval).To(Equal("10m0s"))
		for _, on := range []*bool{s.ReclaimModelsEnabled, s.ReclaimOutputsEnabled, s.ReclaimStagingEnabled} {
			Expect(*on).To(BeFalse())
		}
		Expect(*s.ReclaimModelsMaxSize).To(BeEmpty())
		Expect(*s.ReclaimModelsMinFree).To(Equal("auto"))
		Expect(*s.ReclaimModelsTTL).To(BeEmpty())
		Expect(*s.ReclaimOutputsTTL).To(Equal("7d"))
		Expect(*s.ReclaimOutputsMinFree).To(BeEmpty())
		Expect(*s.ReclaimStagingTTL).To(Equal("6h"))
		for _, p := range []*string{s.ReclaimModelsPolicy, s.ReclaimOutputsPolicy, s.ReclaimStagingPolicy} {
			Expect(*p).To(Equal("lru"))
		}
	})

	It("matches the option-less baseline, so no default looks like an env override", func() {
		// The CLI passes the flag defaults, which are empty values and 10m.
		cli := config.NewApplicationConfig(config.WithReclaim(config.ReclaimConfig{Interval: 10 * time.Minute}))
		got, base := cli.ToRuntimeSettings(), config.DefaultRuntimeBaseline().ToRuntimeSettings()
		Expect(got.ReclaimInterval).To(Equal(base.ReclaimInterval))
		Expect(got.ReclaimModelsMinFree).To(Equal(base.ReclaimModelsMinFree))
		Expect(got.ReclaimOutputsTTL).To(Equal(base.ReclaimOutputsTTL))
		Expect(got.ReclaimStagingTTL).To(Equal(base.ReclaimStagingTTL))
		Expect(got.ReclaimModelsPolicy).To(Equal(base.ReclaimModelsPolicy))
	})

	It("reports the env/CLI values through the snapshot", func() {
		o := config.NewApplicationConfig(config.WithReclaim(config.ReclaimConfig{
			Interval: time.Hour,
			Models:   reclaim.Settings{Enabled: true, MaxSize: "200GB", MinFree: "50GB", TTL: "30d", Policy: "lru"},
		}))
		s := o.ToRuntimeSettings()
		Expect(*s.ReclaimInterval).To(Equal("1h0m0s"))
		Expect(*s.ReclaimModelsEnabled).To(BeTrue())
		Expect(*s.ReclaimModelsMaxSize).To(Equal("200GB"))
		Expect(*s.ReclaimModelsMinFree).To(Equal("50GB"))
		Expect(*s.ReclaimModelsTTL).To(Equal("30d"))
	})

	It("applies runtime values live, without a restart", func() {
		o := config.NewApplicationConfig()
		on, max, free, ttl, iv := true, "1TB", "5%", "12h", "30s"
		restart := o.ApplyRuntimeSettings(&config.RuntimeSettings{
			ReclaimInterval: &iv, ReclaimOutputsEnabled: &on, ReclaimOutputsMaxSize: &max,
			ReclaimOutputsMinFree: &free, ReclaimOutputsTTL: &ttl,
		})
		Expect(restart).To(BeFalse())
		r := o.ReclaimSnapshot()
		Expect(r.EffectiveInterval()).To(Equal(30 * time.Second))
		Expect(r.Outputs).To(Equal(reclaim.Settings{Enabled: true, MaxSize: "1TB", MinFree: "5%", TTL: "12h"}))
		Expect(r.Models.Enabled).To(BeFalse())
		_, limits, err := r.For(reclaim.CategoryOutputs).Resolve(reclaim.CategoryOutputs)
		Expect(err).NotTo(HaveOccurred())
		Expect(limits.MaxSize).To(Equal(int64(1000 * 1000 * 1000 * 1000)))
		Expect(limits.TTL).To(Equal(12 * time.Hour))
	})

	It("refuses bad runtime values and keeps the old ones", func() {
		o := config.NewApplicationConfig(config.WithReclaim(config.ReclaimConfig{
			Staging: reclaim.Settings{Enabled: true, MaxSize: "10GB"},
		}))
		badSize, badFree, badTTL, badPolicy, badIv, shortIv := "lots", "200%", "someday", "fifo", "often", "1s"
		o.ApplyRuntimeSettings(&config.RuntimeSettings{
			ReclaimStagingMaxSize: &badSize, ReclaimStagingMinFree: &badFree, ReclaimStagingTTL: &badTTL,
			ReclaimStagingPolicy: &badPolicy, ReclaimInterval: &badIv,
		})
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ReclaimInterval: &shortIv})
		r := o.ReclaimSnapshot()
		Expect(r.Staging).To(Equal(reclaim.Settings{Enabled: true, MaxSize: "10GB"}))
		Expect(r.Interval).To(BeZero())
	})

	It("returns clear errors from the API validation", func() {
		for want, s := range map[string]config.RuntimeSettings{
			"reclaim_interval": {ReclaimInterval: strPtr("often")},
			"at least":         {ReclaimInterval: strPtr("1s")},
			"models max_size":  {ReclaimModelsMaxSize: strPtr("lots")},
			"outputs min_free": {ReclaimOutputsMinFree: strPtr("200%")},
			"staging ttl":      {ReclaimStagingTTL: strPtr("someday")},
			"only \"lru\"":     {ReclaimModelsPolicy: strPtr("random")},
		} {
			Expect(config.ValidateReclaimSettings(s)).To(MatchError(ContainSubstring(want)), want)
		}
		Expect(config.ValidateReclaimSettings(config.RuntimeSettings{
			ReclaimInterval: strPtr("10m"), ReclaimModelsMaxSize: strPtr("200GB"), ReclaimModelsMinFree: strPtr("10%"),
			ReclaimOutputsTTL: strPtr("7d"), ReclaimStagingPolicy: strPtr("lru"), ReclaimModelsEnabled: boolPtr(true),
		})).To(Succeed())
		Expect(config.ValidateReclaimSettings(config.RuntimeSettings{})).To(Succeed())
	})

	It("validates a whole config", func() {
		Expect(config.ReclaimConfig{}.Validate()).To(Succeed())
		Expect(config.ReclaimConfig{Interval: time.Second}.Validate()).To(HaveOccurred())
		Expect(config.ReclaimConfig{Models: reclaim.Settings{MaxSize: "x"}}.Validate()).To(MatchError(ContainSubstring("models max_size")))
	})

	It("round-trips through runtime_settings.json", func() {
		dir := GinkgoT().TempDir()
		src := config.NewApplicationConfig(config.WithReclaim(config.ReclaimConfig{
			Interval: 5 * time.Minute,
			Models:   reclaim.Settings{Enabled: true, MaxSize: "200GB", MinFree: "20%"},
			Outputs:  reclaim.Settings{Enabled: true, TTL: "3d"},
		}))
		src.DynamicConfigsDir = dir
		Expect(src.WritePersistedSettings(src.ToRuntimeSettings())).To(Succeed())

		read, err := src.ReadPersistedSettings()
		Expect(err).NotTo(HaveOccurred())
		Expect(*read.ReclaimModelsMaxSize).To(Equal("200GB"))
		Expect(*read.ReclaimOutputsTTL).To(Equal("3d"))

		dst := config.NewApplicationConfig()
		dst.ApplyRuntimeSettingsAtStartup(&read)
		r := dst.ReclaimSnapshot()
		Expect(r.EffectiveInterval()).To(Equal(5 * time.Minute))
		Expect(r.Models.Enabled).To(BeTrue())
		Expect(r.Models.MaxSize).To(Equal("200GB"))
		Expect(r.Models.MinFree).To(Equal("20%"))
		Expect(r.Outputs.TTL).To(Equal("3d"))
		Expect(r.Staging.Enabled).To(BeFalse())
	})

	It("lets env/CLI win over the file at startup", func() {
		o := config.NewApplicationConfig(config.WithReclaim(config.ReclaimConfig{
			Models: reclaim.Settings{MaxSize: "100GB"},
		}))
		file := config.RuntimeSettings{ReclaimModelsMaxSize: strPtr("500GB"), ReclaimOutputsMaxSize: strPtr("5GB")}
		o.ApplyRuntimeSettingsAtStartup(&file)
		r := o.ReclaimSnapshot()
		Expect(r.Models.MaxSize).To(Equal("100GB"))
		Expect(r.Outputs.MaxSize).To(Equal("5GB"))
	})
})
