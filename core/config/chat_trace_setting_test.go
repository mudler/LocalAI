package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

var _ = Describe("the chat_trace_capture setting", func() {
	It("is off by default and set by the runtime settings", func() {
		o := config.NewApplicationConfig()
		Expect(o.ChatTraceCapture).To(BeFalse())
		Expect(*o.ToRuntimeSettings().ChatTraceCapture).To(BeFalse())
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatTraceCapture: new(true)})
		Expect(o.ChatTraceCapture).To(BeTrue())
		Expect(*o.ToRuntimeSettings().ChatTraceCapture).To(BeTrue())
	})

	It("is shared by a cluster", func() {
		cluster, local := config.SplitClusterSettings(config.RuntimeSettings{ChatTraceCapture: new(true)})
		Expect(cluster.ChatTraceCapture).NotTo(BeNil())
		Expect(local.ChatTraceCapture).To(BeNil())
	})
})
