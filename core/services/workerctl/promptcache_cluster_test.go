package workerctl_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

var _ = Describe("prompt cache cluster copy payloads", func() {
	It("lists the pull verb", func() {
		Expect(workerctl.AllVerbs()).To(ContainElement("promptcache.pull"))
	})

	It("reads settings without a cluster block as off", func() {
		var s workerctl.PromptCacheSettings
		Expect(json.Unmarshal([]byte(`{"version":"a","max_size_mib":5}`), &s)).To(Succeed())
		Expect(s.Cluster).To(BeNil())
	})

	It("keeps the usage of an older worker without cluster counters", func() {
		var r workerctl.PromptCacheUsageReply
		Expect(json.Unmarshal([]byte(`{"enabled":true}`), &r)).To(Succeed())
		Expect(r.Cluster).To(BeNil())
	})
})
