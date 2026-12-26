package application

import (
	"context"

	"github.com/mudler/LocalAI/core/services/loadoutcome"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the record of the model loads", func() {
	It("keeps why a load on this machine failed", func() {
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		app := &Application{modelLoader: model.NewModelLoader(state)}
		Expect(app.recordLoadOutcomes(context.Background())).To(Succeed())
		DeferCleanup(app.LoadOutcomes().Close)

		_, err = app.modelLoader.Load(
			model.WithModelID("qwen"),
			model.WithModel("qwen.gguf"),
			model.WithBackendString("no-such-backend"),
		)
		Expect(err).To(HaveOccurred())

		got := app.LoadOutcomes().List()
		Expect(got).To(HaveLen(1))
		Expect(got[0].Model).To(Equal("qwen"))
		Expect(got[0].NodeID).To(BeEmpty())
		Expect(got[0].Backend).To(Equal("no-such-backend"))
		Expect(got[0].Status).To(Equal(loadoutcome.StatusFailed))
		Expect(got[0].Error).To(ContainSubstring("backend not found"))
	})
})
