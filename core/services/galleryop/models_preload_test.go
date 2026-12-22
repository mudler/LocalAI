package galleryop_test

import (
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("JSON model preloads", func() {
	It("identifies PRELOAD_MODELS when the value is not a JSON array", func() {
		err := galleryop.ApplyGalleryFromString(nil, nil, false, false, nil, nil, "true", false)

		Expect(err).To(MatchError(And(
			ContainSubstring("PRELOAD_MODELS/--preload-models"),
			ContainSubstring("expected a JSON array"),
		)))
	})

	It("rejects a null PRELOAD_MODELS value", func() {
		err := galleryop.ApplyGalleryFromString(nil, nil, false, false, nil, nil, "null", false)

		Expect(err).To(MatchError(And(
			ContainSubstring("PRELOAD_MODELS/--preload-models"),
			ContainSubstring("expected a JSON array"),
		)))
	})

	It("accepts an empty JSON array", func() {
		Expect(galleryop.ApplyGalleryFromString(nil, nil, false, false, nil, nil, "[]", false)).To(Succeed())
	})
})

var _ = Describe("PRELOAD_MODELS with a locally configured model", func() {
	// The gallery answers "no model found with name"; a config already in the
	// models directory has nothing to install and must not fail the start.
	It("skips the gallery install", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "handwritten.yaml"), []byte("name: handwritten\n"), 0o600)).To(Succeed())
		state := &system.SystemState{Model: system.Model{ModelsPath: dir}}
		loader := model.NewModelLoader(state)

		Expect(galleryop.ApplyGalleryFromString(state, loader, false, false, nil, nil, `[{"id":"handwritten"}]`, false)).To(Succeed())
	})

	// A model installed from a gallery also has <name>.yaml. Its install must
	// run again, so that missing files and backends come back.
	It("still installs a gallery model that already has a config", func() {
		dir := GinkgoT().TempDir()
		index := filepath.Join(dir, "gallery.yaml")
		Expect(os.WriteFile(index, []byte("- name: fromgallery\n  config_file:\n    backend: from-the-gallery\n"), 0o600)).To(Succeed())
		installed := filepath.Join(dir, "fromgallery.yaml")
		Expect(os.WriteFile(installed, []byte("name: fromgallery\n"), 0o600)).To(Succeed())
		state := &system.SystemState{Model: system.Model{ModelsPath: dir}}
		loader := model.NewModelLoader(state)
		galleries := []config.Gallery{{Name: "test", URL: "file://" + index}}

		Expect(galleryop.ApplyGalleryFromString(state, loader, false, false, galleries, nil, `[{"id":"fromgallery"}]`, false)).To(Succeed())
		Expect(os.ReadFile(installed)).To(ContainSubstring("from-the-gallery"))
	})

	// The skip is about a config that exists, not about any name.
	It("still asks the gallery for a name it does not have", func() {
		dir := GinkgoT().TempDir()
		state := &system.SystemState{Model: system.Model{ModelsPath: dir}}
		loader := model.NewModelLoader(state)

		Expect(galleryop.ApplyGalleryFromString(state, loader, false, false, nil, nil, `[{"id":"absent"}]`, false)).To(MatchError(ContainSubstring("no model found")))
	})
})
