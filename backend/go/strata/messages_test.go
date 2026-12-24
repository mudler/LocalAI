// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("image markers in chat messages", func() {
	DescribeTable("maps image placeholders in conversation order",
		func(marker string) {
			opts := &pb.PredictOptions{
				Images: []string{"first", "second", "third"},
				Messages: []*pb.Message{
					{Role: "user", Content: strings.Repeat(marker, 2) + "describe"},
					{Role: "assistant", Content: "two pictures"},
					{Role: "user", Content: marker + "compare"},
				},
			}
			req, err := buildPromptRequest(opts, marker, nil, nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(req.Messages).To(HaveLen(3))
			Expect(req.Messages[1]["content"]).To(Equal("two pictures"))
			var urls []string
			for _, i := range []int{0, 2} {
				parts := req.Messages[i]["content"].([]map[string]any)
				for _, part := range parts {
					if part["type"] == "image_url" {
						urls = append(urls, part["image_url"].(map[string]any)["url"].(string))
					}
				}
			}
			Expect(urls).To(Equal([]string{
				fmt.Sprintf("%s0", imagePlaceholder),
				fmt.Sprintf("%s1", imagePlaceholder),
				fmt.Sprintf("%s2", imagePlaceholder),
			}))
		},
		Entry("default marker", defaultMediaMarker),
		Entry("custom marker", "<image:here>"),
	)

	It("refuses text that carries markers no image answers", func() {
		// mudler/LocalAI#14047: an agent client (opencode) replays its whole
		// history on every request. A tool result quoting the marker — source
		// and logs do — turns into markers with no image behind them, and the
		// refusal then repeats for every later request of the conversation.
		// LocalAI core keeps the messages clean (it strips the markers the
		// request text carries on its own); this pins what the backend needs
		// to be protected from.
		opts := &pb.PredictOptions{
			Messages: []*pb.Message{
				{Role: "user", Content: "why does strata fail?"},
				{Role: "assistant", ToolCalls: `[{"id":"call-1","type":"function","function":{"name":"read","arguments":"{\"file\":\"strata.go\"}"}}]`},
				{Role: "tool", ToolCallId: "call-1", Content: "strata: the messages have 2 image markers (<__media__>) for 0 images\n\tdefaultMediaMarker = \"<__media__>\""},
			},
		}
		_, err := buildPromptRequest(opts, defaultMediaMarker, nil, nil)
		Expect(err).To(MatchError(ContainSubstring("2 image markers (<__media__>) for 0 images")))
	})
})
