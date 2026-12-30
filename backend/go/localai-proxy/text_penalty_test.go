package main

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("localai-proxy penalties", func() {
	var up *fakeUpstream

	BeforeEach(func() {
		up = newFakeUpstream()
		DeferCleanup(up.Close)
	})

	It("forwards frequency_penalty and presence_penalty to chat completions", func() {
		p := loadProxy(up, nil)
		up.replyJSON("/v1/chat/completions", map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}}}})

		_, err := p.PredictRich(&pb.PredictOptions{
			Messages:         []*pb.Message{{Role: "user", Content: "hi"}},
			FrequencyPenalty: 0.5,
			PresencePenalty:  -0.25,
		})
		Expect(err).NotTo(HaveOccurred())
		req := up.last()
		Expect(req.JSON).To(HaveKeyWithValue("frequency_penalty", BeNumerically("==", 0.5)))
		Expect(req.JSON).To(HaveKeyWithValue("presence_penalty", BeNumerically("==", -0.25)))
	})

	It("forwards the penalties on streamed completions too", func() {
		p := loadProxy(up, nil)
		up.script("/v1/completions", scriptedResponse{SSE: []string{
			sseJSON(map[string]any{"choices": []any{map[string]any{"text": "a"}}}),
			"[DONE]",
		}})

		out := make(chan *pb.Reply, 8)
		Expect(p.PredictStreamRich(&pb.PredictOptions{Prompt: "x", FrequencyPenalty: 1.5, PresencePenalty: 0.75}, out)).To(Succeed())
		req := up.last()
		Expect(req.JSON).To(HaveKeyWithValue("frequency_penalty", BeNumerically("==", 1.5)))
		Expect(req.JSON).To(HaveKeyWithValue("presence_penalty", BeNumerically("==", 0.75)))
	})

	It("omits the penalties when they are not set", func() {
		p := loadProxy(up, nil)
		up.replyJSON("/v1/completions", map[string]any{"choices": []any{map[string]any{"text": "t"}}})

		_, err := p.PredictRich(&pb.PredictOptions{Prompt: "x"})
		Expect(err).NotTo(HaveOccurred())
		req := up.last()
		Expect(req.JSON).NotTo(HaveKey("frequency_penalty"))
		Expect(req.JSON).NotTo(HaveKey("presence_penalty"))
	})
})
