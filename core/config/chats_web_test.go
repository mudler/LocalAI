package config_test

import (
	"github.com/mudler/LocalAI/core/config"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the chats' web tool settings", func() {
	It("reads a port list, with 80 and 443 for an empty one", func() {
		Expect(config.ParsePorts("")).To(Equal([]int{80, 443}))
		Expect(config.ParsePorts(" 443, 80 ,443,8080")).To(Equal([]int{443, 80, 8080}))
		for _, bad := range []string{"0", "65536", "80,", "http", "-1", "80;443"} {
			_, err := config.ParsePorts(bad)
			Expect(err).To(HaveOccurred(), bad)
		}
	})

	It("accepts only an http(s) SearXNG address without credentials", func() {
		Expect(config.ValidateSearXNGURL("")).To(Succeed())
		Expect(config.ValidateSearXNGURL("http://searx.lan:8888")).To(Succeed())
		for _, bad := range []string{"searx.example.org", "ftp://x/", "https://", "https://u:p@x/"} {
			Expect(config.ValidateSearXNGURL(bad)).NotTo(Succeed(), bad)
		}
	})

	It("reads the order of the search providers, with a default that keeps SearXNG alone", func() {
		Expect(config.ParseSearchProviders("", false)).To(Equal([]string{"duckduckgo", "brave_html", "bing_html"}))
		Expect(config.ParseSearchProviders(" ", true)).To(Equal([]string{"searxng"}))
		Expect(config.ParseSearchProviders("Bing_HTML, searxng,", false)).To(Equal([]string{"bing_html", "searxng"}))
		for _, bad := range []string{"google", "duckduckgo,duckduckgo", ",", "brave"} {
			_, err := config.ParseSearchProviders(bad, false)
			Expect(err).To(HaveOccurred(), bad)
		}
		o := &config.ApplicationConfig{ChatsWebSearchProviders: "duckduckgo"}
		bad, good := "nope", " brave_html,duckduckgo "
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsWebSearchProviders: &bad})
		Expect(o.ChatsWebSearchProviders).To(Equal("duckduckgo"), "a bad list in the file is not taken")
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsWebSearchProviders: &good})
		Expect(o.ChatsWebSearchProviders).To(Equal("brave_html,duckduckgo"))
		Expect(o.ToRuntimeSettings().ChatsWebSearchProviders).To(HaveValue(Equal("brave_html,duckduckgo")))
	})

	It("keeps both tools on until an administrator switches one off", func() {
		o := &config.ApplicationConfig{}
		Expect(o.ToRuntimeSettings().ChatsWebSearch).To(HaveValue(BeTrue()))
		Expect(o.ToRuntimeSettings().ChatsWebFetch).To(HaveValue(BeTrue()))
		off := false
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsWebFetch: &off})
		Expect(o.DisableChatsWebFetch).To(BeTrue())
		Expect(o.DisableChatsWebSearch).To(BeFalse())
		bad := "x"
		o.ChatsWebPorts = "80"
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsWebPorts: &bad})
		Expect(o.ChatsWebPorts).To(Equal("80"), "a bad list in the file is not taken")
	})

	It("keeps the saved agents of the chats on until an administrator switches them off", func() {
		o := &config.ApplicationConfig{}
		Expect(o.ToRuntimeSettings().ChatsSavedAgents).To(HaveValue(BeTrue()))
		off := false
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsSavedAgents: &off})
		Expect(o.DisableChatsSavedAgents).To(BeTrue())
		Expect(o.ToRuntimeSettings().ChatsSavedAgents).To(HaveValue(BeFalse()))
	})

	It("keeps the two LocalAI tool groups of the chats on until an administrator switches one off", func() {
		o := &config.ApplicationConfig{}
		Expect(o.ToRuntimeSettings().ChatsLocalAIClient).To(HaveValue(BeTrue()))
		Expect(o.ToRuntimeSettings().ChatsLocalAIAdmin).To(HaveValue(BeTrue()))
		off := false
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsLocalAIAdmin: &off})
		Expect(o.DisableChatsLocalAIAdmin).To(BeTrue())
		Expect(o.DisableChatsLocalAIClient).To(BeFalse())
		Expect(o.ToRuntimeSettings().ChatsLocalAIAdmin).To(HaveValue(BeFalse()))
	})

	It("applies the chat tool budget live, including an explicit zero", func() {
		o := &config.ApplicationConfig{}
		Expect(o.ToRuntimeSettings().ChatsToolBudgetPercent).To(HaveValue(Equal(60)))
		for _, v := range []int{1, 100, 0} {
			o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsToolBudgetPercent: &v})
			Expect(o.ToRuntimeSettings().ChatsToolBudgetPercent).To(HaveValue(Equal(v)))
		}
		for _, v := range []int{-1, 101} {
			o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsToolBudgetPercent: &v})
			Expect(o.EffectiveChatsToolBudgetPercent()).To(BeZero())
		}
	})

	It("defers the large LocalAI tool groups of the chats in auto mode until an administrator says on or off", func() {
		o := &config.ApplicationConfig{}
		Expect(o.ToRuntimeSettings().ChatsToolSearch).To(HaveValue(Equal("auto")))
		on := "on"
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsToolSearch: &on})
		Expect(o.EffectiveChatsToolSearch()).To(Equal("on"))
		Expect(o.ToRuntimeSettings().ChatsToolSearch).To(HaveValue(Equal("on")))
		bad := "sometimes"
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsToolSearch: &bad})
		Expect(o.EffectiveChatsToolSearch()).To(Equal("on"), "a value that is not a mode is refused")
		off := " OFF "
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsToolSearch: &off})
		Expect(o.EffectiveChatsToolSearch()).To(Equal("off"))
		empty := ""
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsToolSearch: &empty})
		Expect(o.EffectiveChatsToolSearch()).To(Equal("auto"))
	})

	It("keeps the work folder of the chats on until an administrator turns it off", func() {
		o := &config.ApplicationConfig{}
		Expect(o.ToRuntimeSettings().ChatsWorkFolder).To(HaveValue(BeTrue()))
		off := false
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsWorkFolder: &off})
		Expect(o.DisableChatsWorkFolder).To(BeTrue())
		Expect(o.ToRuntimeSettings().ChatsWorkFolder).To(HaveValue(BeFalse()))
	})

	It("keeps the file text index on with a 2 MiB cap until an administrator changes them", func() {
		o := &config.ApplicationConfig{}
		rs := o.ToRuntimeSettings()
		Expect(rs.ChatsIndexFiles).To(HaveValue(BeTrue()))
		Expect(rs.ChatsIndexMaxTextBytes).To(HaveValue(Equal(2 << 20)))
		off, limit := false, 1<<20
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsIndexFiles: &off, ChatsIndexMaxTextBytes: &limit})
		Expect(o.DisableChatsIndexFiles).To(BeTrue())
		Expect(o.EffectiveChatsIndexMaxTextBytes()).To(Equal(1 << 20))
		tiny := 10
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsIndexMaxTextBytes: &tiny})
		Expect(o.ChatsIndexMaxTextBytes).To(Equal(1<<20), "a cap out of range is not taken")
	})

	It("limits Extract to 1 GiB and 20000 entries, with 7z and RAR off, until an administrator changes them", func() {
		o := &config.ApplicationConfig{}
		rs := o.ToRuntimeSettings()
		Expect(rs.ChatsExtractMaxBytes).To(HaveValue(Equal(int64(1 << 30))))
		Expect(rs.ChatsExtractMaxEntries).To(HaveValue(Equal(20000)))
		Expect(rs.ChatsExtractSevenZipRar).To(HaveValue(BeFalse()))
		bytes, entries, on := int64(8<<20), 50, true
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsExtractMaxBytes: &bytes, ChatsExtractMaxEntries: &entries, ChatsExtractSevenZipRar: &on})
		Expect(o.EffectiveChatsExtractMaxBytes()).To(Equal(int64(8 << 20)))
		Expect(o.EffectiveChatsExtractMaxEntries()).To(Equal(50))
		Expect(o.ChatsExtractSevenZipRar).To(BeTrue())
		tiny, huge := int64(10), 5000000
		o.ApplyRuntimeSettings(&config.RuntimeSettings{ChatsExtractMaxBytes: &tiny, ChatsExtractMaxEntries: &huge})
		Expect(o.EffectiveChatsExtractMaxBytes()).To(Equal(int64(8<<20)), "a value out of range is not taken")
		Expect(o.EffectiveChatsExtractMaxEntries()).To(Equal(50))
	})
})
