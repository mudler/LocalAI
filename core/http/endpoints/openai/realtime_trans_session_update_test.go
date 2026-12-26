package openai

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A session can start without an input transcription config (a sound-detection
// only pipeline, or an any-to-any one that does not transcribe its input). A
// transcription session.update on such a session must set the language and
// prompt instead of dereferencing the missing config.
var _ = Describe("transcription session.update without an input transcription config", func() {
	It("creates the config and applies language and prompt", func() {
		dir := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).NotTo(HaveOccurred())
		cl := config.NewModelConfigLoader(dir)
		ml := model.NewModelLoader(state)
		appConfig := config.NewApplicationConfig(config.WithSystemState(state))

		session := &Session{ID: "sess_test"}
		update := &types.SessionUnion{
			Transcription: &types.TranscriptionSession{
				Audio: &types.TranscriptionSessionAudio{
					Input: &types.SessionAudioInput{
						Transcription: &types.AudioTranscription{Language: "de", Prompt: "names"},
					},
				},
			},
		}

		Expect(func() {
			Expect(updateTransSession(session, update, cl, ml, appConfig, nil, nil)).To(Succeed())
		}).NotTo(Panic())
		Expect(session.InputAudioTranscription).NotTo(BeNil())
		Expect(session.InputAudioTranscription.Language).To(Equal("de"))
		Expect(session.InputAudioTranscription.Prompt).To(Equal("names"))
		Expect(session.TranscriptionOnly).To(BeTrue())
	})
})
