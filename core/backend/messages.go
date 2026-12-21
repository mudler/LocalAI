// SPDX-License-Identifier: MIT

package backend

import (
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
)

func tokenizerMessages(messages schema.Messages, c *config.ModelConfig) []*proto.Message {
	converted := messages.ToProto()
	name := strings.TrimSuffix(c.Backend, "-development")
	if name != "strata" && !strings.HasSuffix(name, "-strata") {
		return converted
	}

	marker := ""
	for _, option := range c.Options {
		key, value, _ := strings.Cut(option, ":")
		if strings.TrimSpace(key) == "media_marker" {
			marker = strings.TrimSpace(value)
		}
	}
	if marker == "" {
		marker = templates.DefaultMultiMediaMarker
	}
	// Unlike llama.cpp, Strata consumes markers in the proto message text to
	// associate the flat image list with the original conversation turns.
	//
	// The marker is a sentinel LocalAI writes itself, one per image, right
	// here. Text arriving with the request — prompts and tool results — must
	// not carry it verbatim: the backend reads every marker in the content as
	// an image placeholder, and a request whose text quotes the marker (code
	// and logs do) is refused for having markers no image answers. As the
	// client keeps that text in its history, every later request is refused
	// too and the conversation never recovers (mudler/LocalAI#14047). Strip
	// those occurrences, so the only markers left in the messages are the
	// ones written for the images below.
	for i, message := range messages {
		text := strings.ReplaceAll(message.StringContent, marker, "")
		if len(message.StringImages) > 0 {
			converted[i].Content = strings.Repeat(marker, len(message.StringImages)) + text
		} else {
			converted[i].Content = strings.ReplaceAll(converted[i].Content, marker, "")
		}
	}
	return converted
}
