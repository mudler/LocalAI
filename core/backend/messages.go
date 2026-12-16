// SPDX-License-Identifier: MIT

package backend

import (
	"strings"
	"unicode/utf8"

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
	// The backend reads every marker in the content as an image placeholder, so
	// request text that quotes the marker (code and logs do) would take the image
	// of another message, or get the request refused by Strata, on every later
	// turn too, because the client keeps the text in its history
	// (mudler/LocalAI#14047). Break those occurrences with a zero width space:
	// the text reads the same, and the only markers left are the ones written
	// for the images below.
	first, size := utf8.DecodeRuneInString(marker)
	quoted := string(first) + "\u200b" + marker[size:]
	for i, message := range messages {
		text := strings.ReplaceAll(message.StringContent, marker, quoted)
		if len(message.StringImages) > 0 {
			converted[i].Content = strings.Repeat(marker, len(message.StringImages)) + text
		} else {
			converted[i].Content = strings.ReplaceAll(converted[i].Content, marker, quoted)
		}
	}
}
