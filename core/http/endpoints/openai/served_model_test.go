//go:build auth

package openai

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Served model", func() {
	It("is the bound model, not the query of a multipart request", func() {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		Expect(w.WriteField("model", "bound")).To(Succeed())
		Expect(w.Close()).To(Succeed())
		req := httptest.NewRequest(http.MethodPost, "/v1/images/inpainting?model=other", &b)
		req.Header.Set(echo.HeaderContentType, w.FormDataContentType())
		c := echo.New().NewContext(req, httptest.NewRecorder())
		input := &schema.OpenAIRequest{}
		Expect(c.Bind(input)).To(Succeed())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		Expect(servedModelName(c)).To(Equal("bound"))
	})

	It("is checked when a realtime session switches to it", func() {
		check := func(m string) *auth.ModelDenied {
			if m == "allowed" {
				return nil
			}
			return &auth.ModelDenied{Message: "access denied to model: " + m}
		}
		session := &Session{Model: "allowed", InputAudioTranscription: &types.AudioTranscription{Model: "stt"}}
		update := func(model string) *types.SessionUnion {
			return &types.SessionUnion{Realtime: &types.RealtimeSession{Model: model}}
		}
		Expect(userUpdateRefusal(check, session, update("allowed"))).To(Succeed())
		Expect(userUpdateRefusal(check, session, update("other"))).To(MatchError(ContainSubstring("other")))
		Expect(userUpdateRefusal(nil, session, update("other"))).To(Succeed())

		transcription := func(model string) *types.SessionUnion {
			return &types.SessionUnion{Transcription: &types.TranscriptionSession{Audio: &types.TranscriptionSessionAudio{
				Input: &types.SessionAudioInput{Transcription: &types.AudioTranscription{Model: model}},
			}}}
		}
		Expect(userUpdateRefusal(check, session, transcription("stt"))).To(Succeed())
		Expect(userUpdateRefusal(check, session, transcription("other"))).To(HaveOccurred())
	})
})
