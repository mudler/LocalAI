package openai

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

var _ = Describe("Sophon gallery entries in the realtime endpoint", func() {
	It("installs both Talk modes and keeps the shared weights until the last uninstall", func() {
		root := filepath.Join("..", "..", "..", "..", "gallery")
		src, err := os.ReadFile(filepath.Join(root, "models", "index.yaml"))
		Expect(err).NotTo(HaveOccurred())
		index, err := gallery.DecodeModelIndex(src)
		Expect(err).NotTo(HaveOccurred())
		template, err := gallery.ReadConfigFile[gallery.ModelConfig](filepath.Join(root, "virtual.yaml"))
		Expect(err).NotTo(HaveOccurred())
		dir := filepath.Join(GinkgoT().TempDir(), "installed models")
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).NotTo(HaveOccurred())

		var files []gallery.File
		installed := map[string]bool{}
		for _, entry := range index.Entries {
			if entry.ID != "sophon" && entry.ID != "sophon-vad" {
				continue
			}
			model, err := entry.ToGallery()
			Expect(err).NotTo(HaveOccurred())
			Expect(model.URL).To(Equal("github:mudler/LocalAI/gallery/virtual.yaml@master"))
			Expect(model.AdditionalFiles).To(HaveLen(4))
			if files == nil {
				files = append(files, model.AdditionalFiles...)
			}
			Expect(model.AdditionalFiles).To(Equal(files))

			// Substitute small local files for the 21.8 GB download while
			// exercising the installer, config serialization and sidecars.
			base := *template
			base.Files = model.AdditionalFiles
			source := filepath.Join(GinkgoT().TempDir(), "Sophon files")
			Expect(os.MkdirAll(source, 0700)).To(Succeed())
			for i, file := range base.Files {
				Expect(filepath.Base(file.Filename)).To(Equal(file.Filename))
				Expect(file.URI).To(HaveSuffix("/" + file.Filename))
				Expect(file.SHA256).To(MatchRegexp("^[a-f0-9]{64}$"))
				path := filepath.Join(source, file.Filename)
				data := []byte(file.Filename)
				Expect(os.WriteFile(path, data, 0600)).To(Succeed())
				base.Files[i].URI = "file://" + filepath.ToSlash(path)
				base.Files[i].SHA256 = gallery.SHA256Hex(data)
			}
			_, err = gallery.InstallModel(context.Background(), state, entry.ID, &base, model.Overrides, nil, false)
			Expect(err).NotTo(HaveOccurred())
			raw, err := os.ReadFile(filepath.Join(dir, entry.ID+".yaml"))
			Expect(err).NotTo(HaveOccurred())
			cfg := &config.ModelConfig{}
			Expect(yaml.Unmarshal(raw, cfg)).To(Succeed())
			Expect(cfg.Backend).To(Equal("llama-cpp"))
			Expect(cfg.Model).To(Equal(files[0].Filename))
			Expect(cfg.MMProjFileName()).To(Equal(files[1].Filename))
			Expect(cfg.Options).To(ContainElements("parallel:2", "n_ctx_checkpoints:64",
				"sophon_talker:"+files[2].Filename, "sophon_talker_mmproj:"+files[3].Filename))
			Expect(cfg.KnownUsecases).NotTo(BeNil())
			Expect(*cfg.KnownUsecases).To(Equal(config.FLAG_REALTIME_AUDIO))
			code, msg, ok := prepareRealtimeConfig(cfg)
			Expect(ok).To(BeTrue(), code+": "+msg)
			Expect(cfg.Pipeline.IsAnyToAny()).To(BeTrue())
			Expect(cfg.Pipeline.LLM).To(Equal(entry.ID))
			if entry.ID == "sophon-vad" {
				Expect(cfg.Pipeline.VAD).To(Equal("silero-vad-ggml"))
				Expect(defaultSessionTurnDetection(cfg)).NotTo(BeNil())
			} else {
				Expect(cfg.Pipeline.VAD).To(BeEmpty())
				Expect(defaultSessionTurnDetection(cfg)).To(BeNil())
			}
			installed[entry.ID] = true
		}
		Expect(installed).To(HaveLen(2))
		Expect(gallery.DeleteModelFromSystem(state, "sophon")).To(Succeed())
		for _, file := range files {
			Expect(filepath.Join(dir, file.Filename)).To(BeAnExistingFile())
		}
		Expect(gallery.DeleteModelFromSystem(state, "sophon-vad")).To(Succeed())
		for _, file := range files {
			Expect(filepath.Join(dir, file.Filename)).NotTo(BeAnExistingFile())
		}
	})
})
