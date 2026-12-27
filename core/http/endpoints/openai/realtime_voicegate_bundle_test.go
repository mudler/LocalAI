package openai

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/voicerecognition"
	grpcPkg "github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc"
)

// embedBackend plays the parakeet-cpp backend of a bundle: it answers VoiceEmbed
// the way the real backend does, with a vector and the encoder identity.
type embedBackend struct {
	grpcPkg.Backend
	requests []*proto.VoiceEmbedRequest
	verifies []*proto.VoiceVerifyRequest
}

func (b *embedBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *embedBackend) IsBusy() bool                              { return false }
func (b *embedBackend) VoiceEmbed(_ context.Context, req *proto.VoiceEmbedRequest, _ ...grpc.CallOption) (*proto.VoiceEmbedResponse, error) {
	b.requests = append(b.requests, req)
	return &proto.VoiceEmbedResponse{Embedding: []float32{1, 0, 0}, Model: "sha256:abcd"}, nil
}

func (b *embedBackend) VoiceVerify(_ context.Context, req *proto.VoiceVerifyRequest, _ ...grpc.CallOption) (*proto.VoiceVerifyResponse, error) {
	b.verifies = append(b.verifies, req)
	return &proto.VoiceVerifyResponse{Verified: true}, nil
}

// pathStager is a worker that names a staged file after its source.
type pathStager struct{ nodes.FileStager }

func (pathStager) EnsureRemote(_ context.Context, _, localPath, _ string) (string, error) {
	return "/worker" + localPath, nil
}
func (pathStager) ReleaseRemote(context.Context, string, string) error { return nil }

// The operator chose the reference clips, so a worker gets them from any
// directory. The utterance of the client gets no such exception.
var _ = Describe("voice gate references on a worker", func() {
	It("stages reference clips from outside the input directories", func() {
		base := GinkgoT().TempDir()
		tmp, clips := filepath.Join(base, "tmp"), filepath.Join(base, "clips")
		Expect(os.Mkdir(tmp, 0o750)).To(Succeed())
		Expect(os.Mkdir(clips, 0o750)).To(Succeed())
		// The temporary directory is an input directory, so move it aside.
		GinkgoT().Setenv("TMPDIR", tmp)
		reference, utterance := filepath.Join(clips, "alice.wav"), filepath.Join(tmp, "utterance.wav")
		for _, file := range []string{reference, utterance} {
			Expect(os.WriteFile(file, []byte("x"), 0o600)).To(Succeed())
		}

		models := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(models, "voice.yaml"), []byte("name: voice\nbackend: test\nparameters:\n  model: voice.bin\n"), 0o600)).To(Succeed())
		cl := config.NewModelConfigLoader(models)
		Expect(cl.LoadModelConfigsFromPath(models)).To(Succeed())
		state, err := system.GetSystemState(system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())
		appConfig := config.NewApplicationConfig(config.WithSystemState(state))
		fake := &embedBackend{}
		ml := model.NewModelLoader(state)
		ml.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *proto.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://worker", nodes.NewFileStagingClient(fake, pathStager{}, "w")), nil
		})
		gateConfig := config.PipelineVoiceRecognition{Model: "voice", Mode: config.VoiceGateModeVerify, Threshold: 0.5,
			References: []config.VoiceReference{{Name: "alice", Audio: reference}}}

		gate, err := newVoiceGate(gateConfig, cl, ml, appConfig, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(fake.requests).To(HaveLen(1))
		Expect(fake.requests[0].Audio).To(Equal("/worker" + reference))
		_, err = gate.Resolve(context.Background(), reference)
		Expect(err).To(HaveOccurred(), "the utterance must come from an input directory")

		gateConfig.AntiSpoofing = true
		gate, err = newVoiceGate(gateConfig, cl, ml, appConfig, nil)
		Expect(err).NotTo(HaveOccurred())
		res, err := gate.Resolve(context.Background(), utterance)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.speaker.Matched).To(BeTrue())
		Expect(fake.verifies).To(HaveLen(1))
		Expect(fake.verifies[0].Audio2).To(Equal("/worker" + reference))
	})
})

// One bundle model can name every stage of a realtime pipeline, the speaker
// gate included.
var _ = Describe("realtime pipeline with a bundle model on every stage", func() {
	It("builds the pipeline and resolves speakers through the bundle's VoiceEmbed", func() {
		dir := GinkgoT().TempDir()
		configs := map[string]string{
			"bundle": `name: bundle
backend: parakeet-cpp
parameters:
  model: parakeet-cpp/bundle.gguf
known_usecases: [transcript, vad, sound_classification, speaker_recognition]
options: ["vad:true", "diar_component:diar", "sound_component:ced", "speaker_component:voice"]
`,
			"llm": "name: llm\nbackend: test\nparameters:\n  model: llm.bin\n",
			"tts": "name: tts\nbackend: test\nparameters:\n  model: tts.bin\n",
			"pipe": `name: pipe
pipeline:
  vad: bundle
  transcription: bundle
  sound_detection: bundle
  llm: llm
  tts: tts
  disable_warmup: true
  voice_recognition:
    model: bundle
    mode: identify
    threshold: 0.5
`,
		}
		for name, body := range configs {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o644)).To(Succeed())
		}
		cl := config.NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).NotTo(HaveOccurred())
		appConfig := config.NewApplicationConfig(config.WithSystemState(state))
		ml := model.NewModelLoader(state)

		bundleCfg, ok := cl.GetModelConfig("bundle")
		Expect(ok).To(BeTrue())
		Expect(bundleCfg.HasUsecases(config.FLAG_SPEAKER_RECOGNITION)).To(BeTrue())
		fake := &embedBackend{}
		loaded := model.NewModelWithClient(bundleCfg.ModelID(), "in-process", fake)
		loaded.MarkHealthy()
		_, err = ml.LoadModel(bundleCfg.ModelID(), bundleCfg.Model, func(_, _, _ string) (*model.Model, error) { return loaded, nil })
		Expect(err).NotTo(HaveOccurred())

		pipe, err := cl.LoadModelConfigFileByNameDefaultOptions("pipe", appConfig)
		Expect(err).NotTo(HaveOccurred())
		_, err = newModel(&pipe.Pipeline, cl, ml, appConfig, nil, nil)
		Expect(err).NotTo(HaveOccurred())

		registry := &fakeRegistry{matches: []voicerecognition.Match{
			{Distance: 0.1, Metadata: voicerecognition.Metadata{Name: "alice"}},
		}}
		gate, err := newVoiceGate(*pipe.Pipeline.VoiceRecognition, cl, ml, appConfig, registry)
		Expect(err).NotTo(HaveOccurred())

		res, err := gate.Resolve(context.Background(), "utterance.wav")
		Expect(err).NotTo(HaveOccurred())
		Expect(res.speaker.Name).To(Equal("alice"))
		Expect(fake.requests).To(HaveLen(1))
		Expect(fake.requests[0].Audio).To(Equal("utterance.wav"))
	})
})
