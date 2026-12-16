// SPDX-License-Identifier: MIT

package backend_test

import (
	"context"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
)

type liveBackend struct{ priorityBackend }

func (b *liveBackend) PredictStream(_ context.Context, in *pb.PredictOptions, emit func(*pb.Reply), _ ...ggrpc.CallOption) error {
	b.predict = in
	emit(&pb.Reply{ProgressTokens: 1})
	emit(&pb.Reply{ProgressTokens: 3, ProgressOnly: true})
	emit(&pb.Reply{ProgressTokens: 4, Message: []byte("hello"), ChatDeltas: []*pb.ChatDelta{{Content: "hello"}}})
	emit(&pb.Reply{ProgressTokens: 5, ProgressOnly: true})
	emit(&pb.Reply{Tokens: 5, PromptTokens: 12, TimingTokenGeneration: 200})
	return nil
}

var _ = Describe("Live local progress", func() {
	It("opts into counters without changing role, content, or final usage callbacks", func() {
		rec := &liveBackend{}
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://progress", rec), nil
		})
		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		cl := config.NewModelConfigLoader(GinkgoT().TempDir())
		cfg := identityModelCfg()
		var output []string
		var usage []int
		callback := func(text string, u backend.TokenUsage) bool {
			output = append(output, text)
			usage = append(usage, u.Completion)
			return true
		}
		fn, err := backend.ModelInference(context.Background(), "hi", nil, nil, nil, nil, loader, &cfg, cl, appCfg, callback, "", "", nil, nil, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		response, err := fn()
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.predict.GetReportTokenProgress()).To(BeTrue())
		Expect(output).To(Equal([]string{"", "hello", ""}))
		Expect(usage).To(Equal([]int{0, 0, 5}))
		Expect(response.Response).To(Equal("hello"))
		Expect(response.ChatDeltas).To(HaveLen(1))
		Expect(response.Usage.Completion).To(Equal(5))
		Expect(response.Usage.Prompt).To(Equal(12))
		Expect(response.Usage.TimingTokenGeneration).To(BeNumerically("==", 200))
	})
})
