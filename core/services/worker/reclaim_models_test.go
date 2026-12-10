// SPDX-License-Identifier: MIT
package worker

import (
	"context"
	"os"
	"path/filepath"

	"github.com/alecthomas/kong"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/workerctl"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type recordingTracker struct {
	events []string
	refuse error
}

func (t *recordingTracker) Touch(model, _ string) { t.events = append(t.events, "touch "+model) }

func (t *recordingTracker) Receive(_ context.Context, model, _ string, incoming, _ int64) (func(bool), error) {
	if t.refuse != nil {
		return nil, t.refuse
	}
	t.events = append(t.events, "receive "+model)
	return func(ok bool) {
		if ok && incoming > 0 {
			t.events = append(t.events, "done")
		}
	}, nil
}

var _ = Describe("Worker storage reclaim of staged models", func() {
	parse := func(args ...string) Config {
		GinkgoHelper()
		cfg := Config{}
		parser, err := kong.New(&cfg, kong.Vars{"backendssystempath": "/var/lib/local-ai/backends", "basepath": GinkgoT().TempDir(), "galleries": "[]", "backends": "[]"})
		Expect(err).NotTo(HaveOccurred())
		_, err = parser.Parse(append([]string{"--register-to=http://example.invalid:8080"}, args...))
		Expect(err).NotTo(HaveOccurred())
		return cfg
	}

	It("is on by default and takes the defaults of the models category", func() {
		cfg := parse()
		Expect(cfg.ReclaimModelsEnabled).To(BeTrue())
		_, limits, err := cfg.modelsReclaimSettings().Resolve(reclaim.CategoryModels)
		Expect(err).ToNot(HaveOccurred())
		Expect(limits).To(Equal(reclaim.Limits{MinFree: reclaim.MinFree{Percent: 10}}))
	})

	It("reads the flags", func() {
		cfg := parse("--reclaim-models-enabled", "--reclaim-models-max-size=10GB", "--reclaim-models-min-free=15%",
			"--reclaim-models-ttl=7d", "--reclaim-models-policy=lru")
		Expect(cfg.modelsReclaimSettings()).To(Equal(reclaim.Settings{Enabled: true, MaxSize: "10GB", MinFree: "15%", TTL: "7d", Policy: "lru"}))
		Expect(cfg.validateReclaim()).To(Succeed())
	})

	It("is switched off by the flag", func() {
		Expect(parse("--reclaim-models-enabled=false").ReclaimModelsEnabled).To(BeFalse())
	})

	It("is switched off by the environment", func() {
		GinkgoT().Setenv("LOCALAI_RECLAIM_MODELS_ENABLED", "false")
		Expect(parse().ReclaimModelsEnabled).To(BeFalse())
	})

	It("reads the environment variables", func() {
		GinkgoT().Setenv("LOCALAI_RECLAIM_MODELS_ENABLED", "true")
		GinkgoT().Setenv("LOCALAI_RECLAIM_MODELS_MAX_SIZE", "500MiB")
		GinkgoT().Setenv("LOCALAI_RECLAIM_MODELS_MIN_FREE", "5GB")
		GinkgoT().Setenv("LOCALAI_RECLAIM_MODELS_TTL", "36h")
		GinkgoT().Setenv("LOCALAI_RECLAIM_MODELS_POLICY", "lru")
		Expect(parse().modelsReclaimSettings()).To(Equal(reclaim.Settings{Enabled: true, MaxSize: "500MiB", MinFree: "5GB", TTL: "36h", Policy: "lru"}))
	})

	It("refuses a bad value at start", func() {
		Expect(parse("--reclaim-models-ttl=soon").validateReclaim()).To(MatchError(ContainSubstring("models ttl")))
	})

	It("protects a model with a backend process or a load operation", func() {
		s := &backendSupervisor{processes: map[string]*backendProcess{"a#0": {}}, operations: map[string]*loadOperation{"op": {processKey: "org/b#1"}}}
		Expect(s.holdsModel("a")).To(BeTrue())
		Expect(s.holdsModel("org/b")).To(BeTrue())
		Expect(s.holdsModel("c")).To(BeFalse())
	})

	Describe("files.ensure of a model file", func() {
		var (
			v       *fileStagingVerbs
			tracker *recordingTracker
		)

		BeforeEach(func() {
			root := canonicalWorkerTempDir()
			store, err := storage.NewFilesystemStore(filepath.Join(root, "objects"))
			Expect(err).ToNot(HaveOccurred())
			fm, err := storage.NewFileManager(store, filepath.Join(root, "cache"))
			Expect(err).ToNot(HaveOccurred())
			src := filepath.Join(root, "w.bin")
			Expect(os.WriteFile(src, []byte("weights"), 0o600)).To(Succeed())
			Expect(fm.Upload(context.Background(), "models/a/w.bin", src)).To(Succeed())
			tracker = &recordingTracker{}
			v = &fileStagingVerbs{cfg: &Config{}, fm: fm, staged: tracker}
		})

		req := workerctl.FileEnsureRequest{Key: "models/a/w.bin", Model: "a"}

		It("records a download, and only a question for a cached file", func() {
			Expect(v.ensure(context.Background(), req).Error).To(BeEmpty())
			Expect(tracker.events).To(Equal([]string{"touch a", "receive a", "done"}))
			tracker.events = nil
			Expect(v.ensure(context.Background(), req).Error).To(BeEmpty())
			Expect(tracker.events).To(Equal([]string{"touch a"}))
		})

		It("answers a storage refusal and downloads nothing", func() {
			tracker.refuse = &reclaim.StorageLimitError{Category: reclaim.CategoryModels}
			Expect(v.ensure(context.Background(), req).Error).To(ContainSubstring("storage limit"))
			Expect(v.fm.CacheExists(req.Key)).To(BeFalse())
		})
	})
})
