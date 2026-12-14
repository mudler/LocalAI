// SPDX-License-Identifier: MIT
package gallery_test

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

var _ = Describe("BlueTTS gallery entry", func() {
	It("installs a discoverable TTS config without a missing local model file", func() {
		entries, err := loadGalleryIndex()
		Expect(err).NotTo(HaveOccurred())
		entry, ok := indexEntriesByName(entries)["bluetts-v3"]
		Expect(ok).To(BeTrue())
		Expect(entry.GetKnownUsecases()).NotTo(BeNil())
		Expect(*entry.GetKnownUsecases() & config.FLAG_TTS).To(Equal(config.FLAG_TTS))

		dir := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).NotTo(HaveOccurred())
		data, err := yaml.Marshal([]gallery.GalleryModel{entry})
		Expect(err).NotTo(HaveOccurred())
		path := filepath.Join(dir, "gallery.yaml")
		Expect(os.WriteFile(path, data, 0600)).To(Succeed())
		galleries := []config.Gallery{{Name: "bluetts-test", URL: "file://" + path}}
		err = gallery.InstallModelFromGallery(context.Background(), galleries, nil, state, nil,
			"bluetts-v3", entry, func(string, string, string, float64) {}, false, false, false)
		Expect(err).NotTo(HaveOccurred())

		data, err = os.ReadFile(filepath.Join(dir, "bluetts-v3.yaml"))
		Expect(err).NotTo(HaveOccurred())
		var installed config.ModelConfig
		Expect(yaml.Unmarshal(data, &installed)).To(Succeed())
		Expect(installed.Backend).To(Equal("bluetts"))
		Expect(installed.Model).To(BeEmpty())
		Expect(installed.HasUsecases(config.FLAG_TTS)).To(BeTrue())
		Expect(installed.Options).To(ContainElement("model_id:notmax123/BlueV3-onnx"))
		idx, err := gallery.BuildStorageIndex(state)
		Expect(err).NotTo(HaveOccurred())
		for _, model := range idx.Models {
			if model.Name == "bluetts-v3" {
				Expect(model.Missing).To(BeEmpty())
				return
			}
		}
		Fail("installed BlueTTS model missing from storage index")
	})
})
