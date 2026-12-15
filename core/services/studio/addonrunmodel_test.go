package studio

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/studio/agents"
)

// oneModel is a ClientAssistant that has one chat model, or none.
type oneModel struct{ chat string }

func (oneModel) ClientExecutor() mcpendpoint.ToolExecutor { return nil }
func (o oneModel) FirstModel(_ context.Context, use config.ModelConfigUsecase) (string, error) {
	if use == config.FLAG_CHAT {
		return o.chat, nil
	}
	return "", nil
}

var _ = Describe("the model of an add-on run", func() {
	ctx := context.Background()

	It("takes the model of the agent when it has one", func() {
		s := &Service{}
		m, err := s.runModel(ctx, agents.Agent{Model: "chosen"})
		Expect(err).NotTo(HaveOccurred())
		Expect(m).To(Equal("chosen"))
	})

	It("takes the first installed chat model for an agent that shows as Any model", func() {
		s := &Service{d: Deps{ClientTools: oneModel{chat: "first-chat"}}}
		m, err := s.runModel(ctx, agents.Agent{Model: "  "})
		Expect(err).NotTo(HaveOccurred())
		Expect(m).To(Equal("first-chat"))
	})

	It("refuses when no chat model is installed", func() {
		s := &Service{d: Deps{ClientTools: oneModel{}}}
		_, err := s.runModel(ctx, agents.Agent{})
		Expect(err).To(MatchError(ErrNoModel))
		_, err = (&Service{}).runModel(ctx, agents.Agent{})
		Expect(err).To(MatchError(ErrNoModel))
	})
})
