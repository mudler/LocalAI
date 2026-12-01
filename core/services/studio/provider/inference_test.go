package provider_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/mudler/cogito"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/provider"
)

func inferenceRecorder(events chan<- string) func() provider.InferenceCall {
	return func() provider.InferenceCall {
		events <- "start"
		return provider.InferenceCall{Routed: func(n string) { events <- n }, Finished: func(ok bool) { events <- fmt.Sprintf("finish:%t", ok) }}
	}
}

var _ = Describe("model call attribution", func() {
	It("routes only the serving retry, before its body, and resets on an undisclosed follow-up", func() {
		p := provider.New()
		fs := &fakeSleep{}
		provider.SetSleep(p.Transport(), fs.sleep)
		var calls atomic.Int32
		release := make(chan struct{})
		defer close(release)
		p.Transport().SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch calls.Add(1) {
			case 1:
				w.Header().Set("X-LocalAI-Node", "loading-worker")
				w.WriteHeader(503)
				_, _ = io.WriteString(w, loadingBody)
				return
			case 2:
				w.Header().Set("X-LocalAI-Node", "serving-worker")
				w.(http.Flusher).Flush()
				<-release
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1}}`)
		}))
		events := make(chan string, 16)
		llm := p.LLMWith(nil, "m", provider.Params{StartInference: inferenceRecorder(events), OnUsage: func(u provider.Usage) { events <- "usage:" + u.Node }})
		done := make(chan error, 1)
		go func() { _, _, err := llm.CreateChatCompletion(context.Background(), userRequest("first")); done <- err }()
		Eventually(events).Should(Receive(Equal("start")))
		Eventually(events).Should(Receive(Equal("serving-worker")))
		release <- struct{}{}
		Eventually(done).Should(Receive(BeNil()))
		Expect(events).To(Receive(Equal("usage:serving-worker")))
		Expect(events).To(Receive(Equal("finish:true")))
		_, _, err := llm.CreateChatCompletion(context.Background(), userRequest("next"))
		Expect(err).NotTo(HaveOccurred())
		Expect(events).To(Receive(Equal("start")))
		Expect(events).To(Receive(Equal("usage:")))
		Expect(events).To(Receive(Equal("finish:true")))
		Expect(events).NotTo(Receive())
	})
	DescribeTable("uses the decoded stream outcome even without usage", func(tail string, success bool) {
		p := provider.New()
		p.Transport().SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-LocalAI-Node", "A")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"+tail)
		}))
		events := make(chan string, 8)
		llm := p.LLMWith(nil, "m", provider.Params{StartInference: inferenceRecorder(events)}).(cogito.StreamingLLM)
		stream, err := llm.CreateChatCompletionStream(context.Background(), userRequest("hello"))
		Expect(err).NotTo(HaveOccurred())
		for range stream {
		}
		Expect(events).To(Receive(Equal("start")))
		Expect(events).To(Receive(Equal("A")))
		Expect(events).To(Receive(Equal(fmt.Sprintf("finish:%t", success))))
		Expect(events).NotTo(Receive())
	}, Entry("complete", "data: [DONE]\n\n", true), Entry("cut off", "", false), Entry("in-band error", "data: {\"error\":{\"message\":\"broken\"}}\n\ndata: [DONE]\n\n", false))
	It("finishes an interrupted call without waiting for more bytes", func() {
		p := provider.New()
		release := make(chan struct{})
		defer close(release)
		p.Transport().SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-LocalAI-Node", "A")
			w.(http.Flusher).Flush()
			<-release
		}))
		events := make(chan string, 8)
		llm := p.LLMWith(nil, "m", provider.Params{StartInference: inferenceRecorder(events)}).(cogito.StreamingLLM)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stream, err := llm.CreateChatCompletionStream(ctx, userRequest("hi"))
		Expect(err).NotTo(HaveOccurred())
		Expect(events).To(Receive(Equal("start")))
		Expect(events).To(Receive(Equal("A")))
		cancel()
		Eventually(events).Should(Receive(Equal("finish:false")))
		for range stream {
		}
		Expect(events).NotTo(Receive())
	})
})
