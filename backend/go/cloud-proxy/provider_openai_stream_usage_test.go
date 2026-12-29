package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/gomega"
)

func streamReplies(t *testing.T, cp *CloudProxy) []*pb.Reply {
	t.Helper()
	results := make(chan *pb.Reply, 16)
	err := cp.PredictStreamRich(&pb.PredictOptions{
		Messages: []*pb.Message{{Role: "user", Content: "hi"}},
	}, results)
	NewWithT(t).Expect(err).NotTo(HaveOccurred())
	close(results)
	var replies []*pb.Reply
	for r := range results {
		replies = append(replies, r)
	}
	return replies
}

// The core takes the token counts from the last Reply of a stream, so usage
// that shares a frame with the final text must not be followed by that text.
func TestPredictStreamRich_OpenAI_UsageOnAContentFrame(t *testing.T) {
	g := NewWithT(t)
	srv, _ := fakeOpenAIUpstream(t, func(openAIRequest) (int, string, string) {
		return 200, `data: {"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3}}` +
			"\n\ndata: [DONE]\n\n", "text/event-stream"
	})
	defer srv.Close()

	replies := streamReplies(t, newTranslateCloudProxy(t, srv.URL))

	g.Expect(replies).To(HaveLen(2))
	g.Expect(string(replies[0].GetMessage())).To(Equal("done"))
	g.Expect(replies[1].GetPromptTokens()).To(Equal(int32(7)))
	g.Expect(replies[1].GetTokens()).To(Equal(int32(3)))
}

// Some OpenAI-compatible servers refuse fields they do not know. Asking for
// usage must not stop streaming from working against them.
func TestPredictStreamRich_OpenAI_UpstreamRefusesStreamOptions(t *testing.T) {
	g := NewWithT(t)
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		bodies = append(bodies, body)
		if _, ok := body["stream_options"]; ok {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"detail":[{"type":"extra_forbidden","loc":["body","stream_options"]}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	replies := streamReplies(t, newTranslateCloudProxy(t, srv.URL))

	g.Expect(bodies).To(HaveLen(2))
	g.Expect(bodies[1]).To(HaveKeyWithValue("stream", true))
	g.Expect(bodies[1]).To(HaveKey("messages"))
	g.Expect(replies).To(HaveLen(1))
	g.Expect(string(replies[0].GetMessage())).To(Equal("ok"))
}

// Any other refusal is reported as it is, without a second request.
func TestPredictStreamRich_OpenAI_OtherRefusalIsNotRetried(t *testing.T) {
	g := NewWithT(t)
	calls := 0
	srv, _ := fakeOpenAIUpstream(t, func(openAIRequest) (int, string, string) {
		calls++
		return 400, `{"error":{"message":"context length exceeded"}}`, "application/json"
	})
	defer srv.Close()

	results := make(chan *pb.Reply, 1)
	err := newTranslateCloudProxy(t, srv.URL).PredictStreamRich(&pb.PredictOptions{
		Messages: []*pb.Message{{Role: "user", Content: "hi"}},
	}, results)

	g.Expect(err).To(MatchError(ContainSubstring("context length exceeded")))
	g.Expect(calls).To(Equal(1))
}
