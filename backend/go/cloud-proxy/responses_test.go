// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type responsesTransport func(*http.Request) (*http.Response, error)

func (f responsesTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var _ = Describe("ChatGPT Responses adapter", func() {
	It("sends only stateless streaming input including prior calls and results", func() {
		var req chatRequest
		Expect(json.Unmarshal([]byte(`{"model":"alias","store":true,"max_tokens":10,"messages":[{"role":"system","content":"rules"},{"role":"user","content":"hello"},{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"a","content":"data"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`), &req)).To(Succeed())
		body, err := responsesBody(&req, "real")
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(MatchJSON(`{"model":"real","store":false,"stream":true,"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"},"strict":false,"description":""}]},{"role":"developer","content":"rules"},{"role":"user","content":"hello"},{"type":"function_call","name":"lookup","call_id":"a","arguments":"{}"},{"type":"function_call_output","call_id":"a","output":"data"}]}`))
	})
	const events = "data: " + `{"type":"response.created"}` + "\n\ndata: " + `{"type":"response.output_text.delta","delta":"hello"}` + "\n\ndata: " + `{"type":"response.output_item.done","item":{"type":"function_call","name":"lookup","arguments":"{}","call_id":"a"}}` + "\n\n"
	const done = "data: " + `{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8}}}` + "\n\n"
	run := func(stream bool, s string) (string, error) {
		var body strings.Builder
		in := chatRequest{Stream: stream}
		in.StreamOptions.IncludeUsage = true
		err := writeChatResponse(&in, &http.Response{Body: io.NopCloser(strings.NewReader(s))}, func(b []byte) { body.Write(b) })
		return body.String(), err
	}
	It("returns text and whole tool calls in both chat formats", func() {
		for _, stream := range []bool{false, true} {
			body, err := run(stream, events+done)
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(ContainSubstring(`"content":"hello"`))
			Expect(body).To(ContainSubstring(`"name":"lookup"`))
			Expect(body).To(ContainSubstring(`"finish_reason":"tool_calls"`))
			Expect(body).To(ContainSubstring(`"total_tokens":8`))
			Expect(strings.Contains(body, "[DONE]")).To(Equal(stream))
		}
	})
	It("does not report success when upstream disappears", func() {
		body, err := run(true, events)
		Expect(err).To(HaveOccurred())
		Expect(body).NotTo(ContainSubstring("[DONE]"))
	})

	It("pins the destination, isolates each access token and hides upstream errors", func() {
		c := NewCloudProxy()
		opts := &pb.ProxyOptions{UpstreamUrl: responsesURL, Mode: modeOpenAIOAuth, Provider: providerOpenAI, UpstreamModel: "remote"}
		Expect(c.Load(&pb.ModelOptions{Proxy: opts})).To(Succeed())
		var auth []string
		c.responses.Transport = responsesTransport(func(req *http.Request) (*http.Response, error) {
			defer GinkgoRecover()
			Expect(req.URL.String()).To(Equal(responsesURL))
			Expect(req.Header.Get("X-Caller")).To(BeEmpty())
			auth = append(auth, req.Header.Get("Authorization"))
			body, err := io.ReadAll(req.Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring(`"model":"remote"`))
			if len(auth) == 1 {
				return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("secret upstream error"))}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(events + done))}, nil
		})
		const addr = "test://cloud-openai-oauth"
		grpc.Provide(addr, c)
		client := grpc.NewClient(addr, true, nil, false)
		forward := func(token string) ([]*pb.ForwardReply, error) {
			stream, err := client.Forward(context.Background())
			Expect(err).NotTo(HaveOccurred())
			Expect(stream.Send(&pb.ForwardRequest{
				Path:              "https://invalid.example",
				Headers:           []*pb.ForwardHeader{{Name: "X-Caller", Value: "untrusted"}},
				OpenaiAccessToken: token,
				BodyChunk:         []byte(`{"model":"alias","messages":[{"role":"user","content":"hi"}]}`),
			})).To(Succeed())
			Expect(stream.CloseSend()).To(Succeed())
			var replies []*pb.ForwardReply
			for {
				reply, err := stream.Recv()
				if err == io.EOF {
					return replies, nil
				}
				if err != nil {
					return replies, err
				}
				replies = append(replies, reply)
			}
		}
		for _, token := range []string{"", "expired"} {
			replies, err := forward(token)
			Expect(err).NotTo(HaveOccurred())
			Expect(replies).To(HaveLen(1))
			Expect(replies[0].Status).To(Equal(int32(401)))
		}
		replies, err := forward("fresh")
		Expect(err).NotTo(HaveOccurred())
		Expect(replies).To(HaveLen(2))
		Expect(replies[0].Status).To(Equal(int32(200)))
		Expect(string(replies[1].BodyChunk)).To(ContainSubstring(`"model":"alias"`))
		Expect(auth).To(Equal([]string{"Bearer expired", "Bearer fresh"}))
		opts.UpstreamUrl = "https://invalid.example"
		Expect(c.Load(&pb.ModelOptions{Proxy: opts})).To(HaveOccurred())
		opts.Mode = modePassthrough
		Expect(c.Load(&pb.ModelOptions{Proxy: opts})).To(Succeed())
		_, err = forward("wrong-model")
		Expect(err).To(HaveOccurred())
	})
})
