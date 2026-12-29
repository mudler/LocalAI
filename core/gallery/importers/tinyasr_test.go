package importers_test

import (
	"encoding/json"

	"github.com/mudler/LocalAI/core/gallery/importers"
	hfapi "github.com/mudler/LocalAI/pkg/huggingface-api"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("TinyASRImporter", func() {
	imp := &importers.TinyASRImporter{}

	repo := func(prefs string) importers.Details {
		file := func(p, sha string) hfapi.ModelFile {
			return hfapi.ModelFile{Path: p, SHA256: sha, URL: "https://example.com/" + p}
		}
		return importers.Details{
			URI:         "huggingface://TelegramMessenger/TinyASR",
			Preferences: json.RawMessage(prefs),
			HuggingFace: &hfapi.ModelDetails{Files: []hfapi.ModelFile{
				file("models/zh.tzf.gz", "z"),
				file("models/en-es-it-pt.tzf.gz", "e"),
				file("models/en-ru-uk.tzf.gz", "r"),
				file("models/silero_vad.onnx.gz", "v"),
			}},
		}
	}

	It("detects a pack URL and a repository of packs", func() {
		Expect(imp.Match(importers.Details{URI: "https://example.com/models/it.tzf.gz"})).To(BeTrue())
		Expect(imp.Match(repo(`{}`))).To(BeTrue())
	})

	It("leaves other models and another preferred backend alone", func() {
		Expect(imp.Match(importers.Details{URI: "https://example.com/ggml-base.bin"})).To(BeFalse())
		Expect(imp.Match(repo(`{"backend":"whisper"}`))).To(BeFalse())
		Expect(imp.Match(importers.Details{URI: "x", Preferences: json.RawMessage(`{"backend":"tinyasr"}`)})).To(BeTrue())
	})

	It("imports the default pack with the VAD and no default language", func() {
		cfg, err := imp.Import(repo(`{}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.Name).To(Equal("tinyasr-en-es-it-pt"))
		Expect(cfg.Files).To(HaveLen(2))
		Expect(cfg.Files[0].Filename).To(Equal("tinyasr/en-es-it-pt.tzf.gz"))
		Expect(cfg.Files[0].SHA256).To(Equal("e"))
		Expect(cfg.Files[1].Filename).To(Equal("tinyasr/silero_vad.onnx.gz"))
		Expect(cfg.Files[1].SHA256).To(Equal("v"))
		Expect(cfg.ConfigFile).To(ContainSubstring("backend: tinyasr"))
		Expect(cfg.ConfigFile).NotTo(ContainSubstring("language:"))
	})

	It("picks the pack of the preferred language", func() {
		cfg, err := imp.Import(repo(`{"language":"ru"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(cfg.Files[0].Filename).To(Equal("tinyasr/en-ru-uk.tzf.gz"))
		Expect(cfg.ConfigFile).To(ContainSubstring("language:ru"))
	})

	It("fails on a repository without packs", func() {
		_, err := imp.Import(importers.Details{URI: "x", Preferences: json.RawMessage(`{"backend":"tinyasr"}`)})
		Expect(err).To(HaveOccurred())
	})
})
