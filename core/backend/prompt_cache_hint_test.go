package backend_test

import (
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
)

var _ = Describe("the prompt cache hint of an inference", func() {
	var (
		app   *config.ApplicationConfig
		model config.ModelConfig
		user  context.Context
	)

	BeforeEach(func() {
		app = newAppCfg()
		app.PromptCache.Cluster = true
		model = newModelCfg()
		model.Backend = "llama-cpp"
		user = promptcache.WithNamespace(context.Background(), promptcache.UserNamespace("u1"))
	})

	// hintOf runs an inference and reads the hint where the router gets it.
	hintOf := func(ctx context.Context, prompt string, messages schema.Messages) (distributedhdr.PromptCacheHint, bool) {
		loader, _, routerCtx := newCapturingLoader()
		_, err := backend.ModelInference(ctx, prompt, messages, nil, nil, nil, loader, &model, config.NewModelConfigLoader(""), app,
			nil, "", "", nil, nil, nil, nil)
		Expect(err).To(MatchError(errRouterShortCircuit))
		return distributedhdr.PromptCacheHintFrom(routerCtx())
	}

	It("carries the namespace of the user and the estimated length", func() {
		h, ok := hintOf(user, strings.Repeat("a", 4000), nil)
		Expect(ok).To(BeTrue())
		Expect(h).To(Equal(distributedhdr.PromptCacheHint{NSID: promptcache.NSID(promptcache.Salt("user:u1")), PromptTokens: 1000}))
	})

	It("estimates from the messages when the backend renders the prompt", func() {
		h, ok := hintOf(user, "", schema.Messages{{Role: "user", StringContent: strings.Repeat("a", 4000)}})
		Expect(ok).To(BeTrue())
		Expect(h.PromptTokens).To(BeNumerically("~", 1000, 5))
	})

	It("carries the shared namespace of a model that shares its cache", func() {
		model.Options = []string{"prompt_cache_disk_shared:true"}
		h, ok := hintOf(user, "hi", nil)
		Expect(ok).To(BeTrue())
		Expect(h.NSID).To(Equal(promptcache.SharedNSID))
	})

	DescribeTable("is absent", func(change func()) {
		change()
		_, ok := hintOf(user, "hi", nil)
		Expect(ok).To(BeFalse())
	},
		Entry("when the cluster copy is off", func() { app.PromptCache.Cluster = false }),
		Entry("when the disk cache is off", func() { app.PromptCache.DiskDisabled = true }),
		Entry("for a model kept out of the copy", func() { model.Options = []string{"prompt_cache_disk_cluster:false"} }),
		Entry("for a model with its disk cache off", func() { model.Options = []string{"prompt_cache_disk:false"} }),
		Entry("for a backend without a disk cache", func() { model.Backend = "vllm" }),
		Entry("for a zero-retention request", func() { user = privacy.WithLevel(user, privacy.ZeroRetention) }),
	)
})
