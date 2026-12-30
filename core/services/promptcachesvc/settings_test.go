package promptcachesvc_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
)

var _ = Describe("wire settings of the cluster copy", func() {
	on := config.DefaultPromptCacheConfig()
	on.Cluster = true

	It("sends no cluster block when the copy or the disk tier is off", func() {
		off := config.DefaultPromptCacheConfig()
		off.ClusterUploadMbps = 10
		Expect(promptcachesvc.WireSettings(off, false, 0, "aa").Cluster).To(BeNil())

		noDisk := on
		noDisk.DiskDisabled = true
		Expect(promptcachesvc.WireSettings(noDisk, false, 0).Cluster).To(BeNil())
	})

	It("keeps the version of settings without the cluster copy", func() {
		// The hash of the default settings before the cluster block existed.
		Expect(promptcachesvc.WireSettings(config.DefaultPromptCacheConfig(), false, 0).Version).To(Equal("8e7ee0e1d92f7e57"))
	})

	It("changes the version with the upload limit and the opt-out list", func() {
		base := promptcachesvc.WireSettings(on, false, 0)
		limited := on
		limited.ClusterUploadMbps = 80
		Expect(promptcachesvc.WireSettings(limited, false, 0).Version).ToNot(Equal(base.Version))
		Expect(promptcachesvc.WireSettings(on, false, 0, "aa").Version).ToNot(Equal(base.Version))
	})

	It("sorts the opt-out list and drops repeats", func() {
		a := promptcachesvc.WireSettings(on, false, 0, "bb", "aa", "bb")
		Expect(a.Cluster.OptOut).To(Equal([]string{"aa", "bb"}))
		Expect(a.Version).To(Equal(promptcachesvc.WireSettings(on, false, 0, "aa", "bb").Version))
	})

	It("gives the worker the copy and its upload limit", func() {
		limited := on
		limited.ClusterUploadMbps = 80
		c := promptcachesvc.ConfigOf(promptcachesvc.WireSettings(limited, false, 0))
		Expect(c.Cluster).To(BeTrue())
		Expect(c.ClusterUploadMbps).To(Equal(80))
	})
})
