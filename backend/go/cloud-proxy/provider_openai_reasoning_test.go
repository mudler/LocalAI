package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/gomega"
)

func rawCaptureUpstream(t *testing.T, ct, body string) (*CloudProxy, *map[string]any) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		w.Header().Set("Content-Type", ct)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return newTranslateCloudProxy(t, srv.URL), &captured
}

func TestPredictStream_OpenAI_RequestsUsage(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
	cp, captured := rawCaptureUpstream(t, "text/event-stream", body)
	results := make(chan *pb.Reply, 8)
	go func() {
		_ = cp.PredictStreamRich(&pb.PredictOptions{Messages: []*pb.Message{{Role: "user", Content: "x"}}}, results)
		close(results)
	}()
	for range results {
	}
	so, _ := (*captured)["stream_options"].(map[string]any)
	NewWithT(t).Expect(so).To(HaveKeyWithValue("include_usage", true))
}

func TestPredictStream_OpenAI_ReasoningFields(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"think \"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning\":\"more\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	cp, _ := rawCaptureUpstream(t, "text/event-stream", body)
	results := make(chan *pb.Reply, 8)
	go func() {
		_ = cp.PredictStreamRich(&pb.PredictOptions{Messages: []*pb.Message{{Role: "user", Content: "x"}}}, results)
		close(results)
	}()
	var reasoning, content strings.Builder
	for r := range results {
		for _, d := range r.GetChatDeltas() {
			reasoning.WriteString(d.GetReasoningContent())
			content.WriteString(d.GetContent())
		}
	}
	g := NewWithT(t)
	g.Expect(content.String()).To(Equal("answer"))
	g.Expect(reasoning.String()).To(Equal("think more"))
}

func TestPredict_OpenAI_ReasoningContent(t *testing.T) {
	cp, _ := rawCaptureUpstream(t, "application/json", `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"answer","reasoning_content":"think"}}]}`)
	reply, err := cp.PredictRich(&pb.PredictOptions{Messages: []*pb.Message{{Role: "user", Content: "x"}}})
	g := NewWithT(t)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(reply.GetChatDeltas()).To(HaveLen(1))
	g.Expect(reply.GetChatDeltas()[0].GetReasoningContent()).To(Equal("think"))
}
