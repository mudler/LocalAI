package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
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
	if so == nil || so["include_usage"] != true {
		t.Fatalf("streaming request has no stream_options.include_usage; OpenAI then sends no usage frame. body=%v", *captured)
	}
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
	if content.String() != "answer" || reasoning.String() != "think more" {
		t.Fatalf("content=%q reasoning=%q", content.String(), reasoning.String())
	}
}

func TestPredict_OpenAI_ReasoningContent(t *testing.T) {
	cp, _ := rawCaptureUpstream(t, "application/json", `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"answer","reasoning_content":"think"}}]}`)
	reply, err := cp.PredictRich(&pb.PredictOptions{Messages: []*pb.Message{{Role: "user", Content: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.GetChatDeltas()) == 0 || reply.GetChatDeltas()[0].GetReasoningContent() != "think" {
		t.Fatalf("reasoning dropped: %+v", reply.GetChatDeltas())
	}
}
