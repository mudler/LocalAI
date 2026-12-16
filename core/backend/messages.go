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
	if c.InlineMedia() {
		// The marker is the one this backend process reported: without it the
		// backend attaches the images to the last user message, as by default.
		placeImages(converted, messages, c.MediaMarker)
		return converted
	}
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
	placeImages(converted, messages, marker)
	return converted
}

func placeImages(converted []*proto.Message, messages schema.Messages, marker string) {
	if marker == "" {
		return
	}
	for i, message := range messages {
		if len(message.StringImages) > 0 {
			converted[i].Content = strings.Repeat(marker, len(message.StringImages)) + message.StringContent
		}
	}
}
