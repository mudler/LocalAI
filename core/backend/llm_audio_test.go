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

// audioBackend answers with text and raw PCM, as an any-to-any model does.
type audioBackend struct{ priorityBackend }

func (b *audioBackend) Predict(_ context.Context, in *pb.PredictOptions, _ ...ggrpc.CallOption) (*pb.Reply, error) {
	b.predict = in
	return &pb.Reply{Message: []byte("hi there"), Audio: []byte{1, 2, 3, 4}, AudioSampleRate: 16000}, nil
}

func (b *audioBackend) PredictStream(_ context.Context, in *pb.PredictOptions, emit func(*pb.Reply), _ ...ggrpc.CallOption) error {
	b.predict = in
	emit(&pb.Reply{Message: []byte("hi"), Audio: []byte{1, 2}, AudioSampleRate: 16000})
	emit(&pb.Reply{Message: []byte(" there")})
	emit(&pb.Reply{Audio: []byte{3, 4}, AudioSampleRate: 16000})
	emit(&pb.Reply{Tokens: 3, PromptTokens: 2})
	return nil
}

var _ = Describe("Reply.audio reaches the chat layer", func() {
	run := func(callback func(string, backend.TokenUsage) bool) backend.LLMResponse {
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://audio", &audioBackend{}), nil
		})
		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		cl := config.NewModelConfigLoader(GinkgoT().TempDir())
		cfg := identityModelCfg()
		fn, err := backend.ModelInference(context.Background(), "hi", nil, nil, nil, nil, loader, &cfg, cl, appCfg, callback, "", "", nil, nil, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		resp, err := fn()
		Expect(err).NotTo(HaveOccurred())
		return resp
	}

	It("returns the PCM and its rate from a non-streaming prediction", func() {
		resp := run(nil)
		Expect(resp.Response).To(Equal("hi there"))
		Expect(resp.Audio).To(Equal([]byte{1, 2, 3, 4}))
		Expect(resp.AudioSampleRate).To(Equal(16000))
	})

	It("hands each audio slice to the token callback once and joins them in the response", func() {
		var slices [][]byte
		var rates []int
		resp := run(func(_ string, u backend.TokenUsage) bool {
			if len(u.Audio) > 0 {
				slices = append(slices, append([]byte(nil), u.Audio...))
				rates = append(rates, u.AudioSampleRate)
			}
			return true
		})
		Expect(slices).To(Equal([][]byte{{1, 2}, {3, 4}}))
		Expect(rates).To(Equal([]int{16000, 16000}))
		Expect(resp.Response).To(Equal("hi there"))
		Expect(resp.Audio).To(Equal([]byte{1, 2, 3, 4}))
		Expect(resp.Usage.Audio).To(BeEmpty())
	})
})
