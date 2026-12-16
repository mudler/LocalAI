package hostops

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// routeURLs reads the media URLs of a message as the chat route does: the
// message into schema.Message, a list content encoded again and decoded into
// []schema.Content (core/http/middleware/request.go).
func routeURLs(msg string) []string {
	var m schema.Message
	if json.Unmarshal([]byte(msg), &m) != nil {
		return nil
	}
	list, ok := m.Content.([]any)
	if !ok {
		return nil
	}
	dat, _ := json.Marshal(list)
	var parts []schema.Content
	if json.Unmarshal(dat, &parts) != nil {
		return nil
	}
	var out []string
	for _, p := range parts {
		out = append(out, p.ImageURL.URL, p.AudioURL.URL, p.VideoURL.URL)
	}
	return out
}

var _ = Describe("the media check of model.chat against the chat route", func() {
	It("refuses every message in which the route would read a URL that is not data:", func() {
		const (
			data = `{"url":"data:image/png;base64,AAAA"}`
			web  = `{"url":"https://example.com/a.png"}`
		)
		var msgs []string
		for _, contentKey := range []string{"content", "Content", "CONTENT"} {
			for _, k := range []string{"image_url", "Image_Url", "IMAGE_URL", "audio_url", "Video_URL"} {
				for _, urlObj := range []string{web, data, `{"URL":"https://example.com/a.png"}`, `{"url":"data:x","Url":"https://example.com/a.png"}`, `{"Url":"data:x","url":"https://example.com/a.png"}`} {
					parts := []string{
						`{"type":"image_url","` + k + `":` + urlObj + `}`,
						`{"type":"image_url","image_url":` + data + `,"` + k + `":` + urlObj + `}`,
						`{"type":"image_url","` + k + `":` + urlObj + `,"image_url":` + data + `}`,
						`{"type":"image_url","image_url":` + data + `,"image_url":` + urlObj + `}`,
					}
					for _, p := range parts {
						msgs = append(msgs, `{"role":"user","`+contentKey+`":[{"type":"text","text":"look"},`+p+`]}`)
					}
				}
			}
		}
		fetched := 0
		for _, msg := range msgs {
			var bad bool
			for _, u := range routeURLs(msg) {
				if u != "" && !strings.HasPrefix(strings.ToLower(u), "data:") {
					bad = true
				}
			}
			err := contract.ChatRequest{Messages: []json.RawMessage{json.RawMessage(msg)}}.Validate()
			if bad {
				fetched++
				Expect(err).To(HaveOccurred(), msg)
			}
		}
		Expect(fetched).To(BeNumerically(">", 50), "the cases reach the fetch of the route")
	})
})
