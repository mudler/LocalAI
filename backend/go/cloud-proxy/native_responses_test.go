// SPDX-License-Identifier: MIT
package main

import (
	"context"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"io"
	"net/http"
	"strings"
)

var _ = Describe("Native OpenAI Responses", func() {
	It("keeps native events intact and only forwards stateless plan fields", func() {
		c := NewCloudProxy()
		Expect(c.Load(&pb.ModelOptions{Proxy: &pb.ProxyOptions{Provider: providerOpenAI, Mode: modeOpenAIOAuth, UpstreamUrl: responsesURL, UpstreamModel: "remote"}})).To(Succeed())
		const events = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"
		c.responses.Transport = responsesTransport(func(r *http.Request) (*http.Response, error) {
			Expect(r.URL.String()).To(Equal(responsesURL))
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer test"))
			b, err := io.ReadAll(r.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(b).To(MatchJSON(`{
    "model":"remote","store":false,"stream":true,"instructions":"be brief",
    "reasoning":{"effort":"low"},"input":[
    {"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"lookup"}]},
    {"type":"message","role":"developer","content":"rules"},
    {"type":"function_call_output","call_id":"c","output":"data"}]
   }`))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(events))}, nil
		})
		in := make(chan *pb.ForwardRequest, 1)
		in <- &pb.ForwardRequest{Path: "/v1/responses", OpenaiAccessToken: "test", BodyChunk: []byte(`{
   "store":true,"stream":false,"previous_response_id":"local","background":true,"metadata":{"key":"private"},
   "max_output_tokens":50,"temperature":0.5,"instructions":"be brief","reasoning":{"effort":"low"},
   "tools":[{"type":"function","name":"lookup"}],
   "input":[{"id":"local","type":"message","role":"system","content":"rules"},
    {"type":"function_call_output","call_id":"c","output":"data"}]
  }`)}
		close(in)
		out := make(chan *pb.ForwardReply, 4)
		Expect(c.Forward(context.Background(), in, out)).To(Succeed())
		Expect((<-out).Status).To(Equal(int32(200)))
		Expect(string((<-out).BodyChunk)).To(Equal(events))
	})
	It("rejects unsupported hosted tools", func() {
		_, err := nativeResponsesBody([]byte(`{"input":[],"tools":[{"type":"file_search"}]}`), "remote")
		Expect(err).To(HaveOccurred())
	})
})
