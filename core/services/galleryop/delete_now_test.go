package galleryop

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("DeleteModelNow", func() {
	It("deletes the model in the caller's goroutine and refreshes the loader", func() {
		dir := GinkgoT().TempDir()
		appConfig := &config.ApplicationConfig{SystemState: &system.SystemState{Model: system.Model{ModelsPath: dir}}}
		loader := config.NewModelConfigLoader(dir)
		cfg := filepath.Join(dir, "doomed.yaml")
		weights := filepath.Join(dir, "doomed.gguf")
		Expect(os.WriteFile(cfg, []byte("name: doomed\nbackend: llama-cpp\nparameters:\n  model: doomed.gguf\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(weights, []byte("w"), 0o644)).To(Succeed())
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())

		svc := NewGalleryService(appConfig, nil)
		svc.SetModelManager(&realDeletingManager{state: appConfig.SystemState})
		svc.configLoader, svc.systemState = loader, appConfig.SystemState

		Expect(svc.DeleteModelNow(context.Background(), "doomed")).To(Succeed())
		Expect(cfg).NotTo(BeAnExistingFile())
		Expect(weights).NotTo(BeAnExistingFile())
		_, ok := loader.GetModelConfig("doomed")
		Expect(ok).To(BeFalse())
	})

	It("refuses to run before the service is started", func() {
		svc := NewGalleryService(&config.ApplicationConfig{}, nil)
		Expect(svc.DeleteModelNow(context.Background(), "x")).To(MatchError(ContainSubstring("not started")))
	})
})
