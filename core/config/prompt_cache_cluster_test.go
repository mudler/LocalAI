package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("disk prompt cache cluster copy settings", func() {
	keys := []string{
		"prompt_cache_cluster", "prompt_cache_cluster_max_size_mib",
		"prompt_cache_cluster_user_quota_mib", "prompt_cache_cluster_upload_mbps",
	}

	It("is off with no limits by default", func() {
		s := config.NewApplicationConfig().ToRuntimeSettings()
		Expect(*s.PromptCacheCluster).To(BeFalse())
		Expect(*s.PromptCacheClusterMaxSizeMiB).To(BeZero())
		Expect(*s.PromptCacheClusterUserQuotaMiB).To(BeZero())
		Expect(*s.PromptCacheClusterUploadMbps).To(BeZero())
	})

	It("round-trips the four values through the runtime settings", func() {
		src := config.NewApplicationConfig(
			config.WithPromptCacheCluster(true),
			config.WithPromptCacheClusterMaxSizeMiB(100),
			config.WithPromptCacheClusterUserQuotaMiB(10),
			config.WithPromptCacheClusterUploadMbps(80),
		)
		s := src.ToRuntimeSettings()
		dst := config.NewApplicationConfig()
		dst.ApplyRuntimeSettings(&s)
		Expect(dst.PromptCache.Cluster).To(BeTrue())
		Expect(dst.PromptCache.ClusterMaxSizeMiB).To(Equal(100))
		Expect(dst.PromptCache.ClusterUserQuotaMiB).To(Equal(10))
		Expect(dst.PromptCache.ClusterUploadMbps).To(Equal(80))
	})

	It("refuses a negative number and names the key", func() {
		neg := -1
		for key, s := range map[string]config.RuntimeSettings{
			"prompt_cache_cluster_max_size_mib":   {PromptCacheClusterMaxSizeMiB: &neg},
			"prompt_cache_cluster_user_quota_mib": {PromptCacheClusterUserQuotaMiB: &neg},
			"prompt_cache_cluster_upload_mbps":    {PromptCacheClusterUploadMbps: &neg},
		} {
			Expect(config.ValidateMemorySettings(s)).To(MatchError(ContainSubstring(key)))
			o := config.NewApplicationConfig()
			o.ApplyRuntimeSettings(&s)
			Expect(o.PromptCache).To(Equal(config.NewApplicationConfig().PromptCache), key)
		}
	})

	It("is a cluster memory setting", func() {
		for _, key := range keys {
			scope, ok := config.SettingScopeOf(key)
			Expect(ok).To(BeTrue(), key)
			Expect(scope).To(Equal(config.ScopeClusterMemory), key)
		}
	})

	It("keeps an environment value over a stored one at startup", func() {
		o := config.NewApplicationConfig(config.WithPromptCacheCluster(true), config.WithPromptCacheClusterUploadMbps(50))
		off, mbps, size := false, 10, 7
		o.ApplyRuntimeSettingsAtStartup(&config.RuntimeSettings{
			PromptCacheCluster: &off, PromptCacheClusterUploadMbps: &mbps, PromptCacheClusterMaxSizeMiB: &size,
		})
		Expect(o.PromptCache.Cluster).To(BeTrue())
		Expect(o.PromptCache.ClusterUploadMbps).To(Equal(50))
		Expect(o.PromptCache.ClusterMaxSizeMiB).To(Equal(7))
	})

	It("lets a model opt out", func() {
		Expect(config.PromptCacheModelCluster(nil)).To(BeTrue())
		Expect(config.PromptCacheModelCluster([]string{"prompt_cache_disk_cluster:true"})).To(BeTrue())
		Expect(config.PromptCacheModelCluster([]string{"prompt_cache_disk_cluster:false"})).To(BeFalse())
	})
})
