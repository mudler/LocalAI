package galleryop

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type countingFailMaterializer struct {
	calls atomic.Int32
}

func (m *countingFailMaterializer) Ensure(context.Context, string, modelartifacts.Spec) (modelartifacts.Result, error) {
	m.calls.Add(1)
	return modelartifacts.Result{}, errors.New("unexpected artifact materialization during delete")
}

var _ = Describe("model deletion skips unrelated preload", func() {
	It("does not verify download_files checksums or materialize artifacts for unrelated models", func() {
		dir := GinkgoT().TempDir()
		var httpHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpHits.Add(1)
			http.Error(w, "unexpected download request", http.StatusInternalServerError)
		}))
		defer srv.Close()

		// Unrelated installed model with both a sha256 download_files entry and
		// a managed artifact. If delete invokes PreloadWithContext, the sha256
		// mismatch triggers a re-download against srv (failing the delete) and
		// the materializer call counter increments.
		Expect(os.WriteFile(filepath.Join(dir, "heavy.gguf"), []byte("existing-weights"), 0o644)).To(Succeed())
		heavyYAML := "name: heavy\nbackend: llama-cpp\nparameters:\n  model: heavy.gguf\ndownload_files:\n  - filename: heavy.gguf\n    uri: " + srv.URL + "/heavy.gguf\n    sha256: \"0000000000000000000000000000000000000000000000000000000000000000\"\nartifacts:\n  - name: model\n    target: model\n    source: {type: huggingface, repo: owner/repo}\n"
		Expect(os.WriteFile(filepath.Join(dir, "heavy.yaml"), []byte(heavyYAML), 0o644)).To(Succeed())

		// Remote/proxy model with no local weight files of its own.
		Expect(os.WriteFile(filepath.Join(dir, "remote-proxy.yaml"), []byte("name: remote-proxy\nbackend: openai\nparameters:\n  model: gpt-4o-mini\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "remote-proxy-2.yaml"), []byte("name: remote-proxy-2\nbackend: openai\nparameters:\n  model: gpt-4o-mini\n"), 0o644)).To(Succeed())

		mat := &countingFailMaterializer{}
		appConfig := &config.ApplicationConfig{SystemState: &system.SystemState{Model: system.Model{ModelsPath: dir}}}
		loader := config.NewModelConfigLoader(dir, config.WithArtifactMaterializer(mat))
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())

		svc := NewGalleryService(appConfig, nil)
		svc.SetModelManager(&realDeletingManager{state: appConfig.SystemState})
		svc.configLoader, svc.systemState = loader, appConfig.SystemState

		// Queued modelHandler delete path (POST /models/delete/{name}).
		op := &ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
			ID:                 "delete-op-1",
			GalleryElementName: "remote-proxy",
			Delete:             true,
			Context:            context.Background(),
		}
		Expect(svc.modelHandler(op, loader, appConfig.SystemState)).To(Succeed())
		Expect(filepath.Join(dir, "remote-proxy.yaml")).NotTo(BeAnExistingFile())
		_, ok := loader.GetModelConfig("remote-proxy")
		Expect(ok).To(BeFalse())

		// Synchronous DeleteModelNow path.
		Expect(svc.DeleteModelNow(context.Background(), "remote-proxy-2")).To(Succeed())
		Expect(filepath.Join(dir, "remote-proxy-2.yaml")).NotTo(BeAnExistingFile())
		_, ok = loader.GetModelConfig("remote-proxy-2")
		Expect(ok).To(BeFalse())

		_, heavyExists := loader.GetModelConfig("heavy")
		Expect(heavyExists).To(BeTrue())
		Expect(httpHits.Load()).To(Equal(int32(0)), "delete must not trigger downloads or checksum re-fetches for unrelated models")
		Expect(mat.calls.Load()).To(Equal(int32(0)), "delete must not materialize artifacts for unrelated models")
	})

	It("preserves preloaded in-memory fields on unrelated unchanged models", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "url-model.yaml"), []byte("name: url-model\nbackend: llama-cpp\nparameters:\n  model: weights.gguf\nmmproj: https://example.invalid/mmproj.gguf\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "doomed.yaml"), []byte("name: doomed\nbackend: openai\nparameters:\n  model: gpt-4o-mini\n"), 0o644)).To(Succeed())

		appConfig := &config.ApplicationConfig{SystemState: &system.SystemState{Model: system.Model{ModelsPath: dir}}}
		loader := config.NewModelConfigLoader(dir)
		Expect(loader.LoadModelConfigsFromPath(dir)).To(Succeed())

		// Simulate startup Preload having resolved the remote mmproj URL to a local file in memory.
		cfgs := loader.GetAllModelsConfigs()
		for i := range cfgs {
			if cfgs[i].Name == "url-model" {
				cfgs[i].MMProj = "mmproj.gguf"
			}
		}
		loader.ReplaceModelConfigs(cfgs)

		svc := NewGalleryService(appConfig, nil)
		svc.SetModelManager(&realDeletingManager{state: appConfig.SystemState})
		svc.configLoader, svc.systemState = loader, appConfig.SystemState

		Expect(svc.DeleteModelNow(context.Background(), "doomed")).To(Succeed())
		_, doomedExists := loader.GetModelConfig("doomed")
		Expect(doomedExists).To(BeFalse())

		preserved, ok := loader.GetModelConfig("url-model")
		Expect(ok).To(BeTrue())
		Expect(preserved.MMProj).To(Equal("mmproj.gguf"))
	})
})
