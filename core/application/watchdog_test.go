package application

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("extractModelGroupsFromConfigs", func() {
	It("returns an empty map when no config declares groups", func() {
		out := extractModelGroupsFromConfigs([]config.ModelConfig{
			{Name: "a"},
			{Name: "b"},
		})
		Expect(out).To(BeEmpty())
	})

	It("returns each model's normalized groups", func() {
		out := extractModelGroupsFromConfigs([]config.ModelConfig{
			{Name: "a", ConcurrencyGroups: []string{" heavy ", "vision", "heavy"}},
			{Name: "b", ConcurrencyGroups: []string{"heavy"}},
			{Name: "c"}, // no groups → omitted
		})
		Expect(out).To(HaveLen(2))
		Expect(out["a"]).To(Equal([]string{"heavy", "vision"}))
		Expect(out["b"]).To(Equal([]string{"heavy"}))
		Expect(out).ToNot(HaveKey("c"))
	})

	It("omits models whose groups normalize to empty", func() {
		out := extractModelGroupsFromConfigs([]config.ModelConfig{
			{Name: "blanks", ConcurrencyGroups: []string{"", "  "}},
		})
		Expect(out).To(BeEmpty())
	})

	It("skips disabled models so they cannot block loading after re-enable", func() {
		disabled := true
		out := extractModelGroupsFromConfigs([]config.ModelConfig{
			{Name: "a", ConcurrencyGroups: []string{"heavy"}, Disabled: &disabled},
			{Name: "b", ConcurrencyGroups: []string{"heavy"}},
		})
		Expect(out).To(HaveLen(1))
		Expect(out).To(HaveKey("b"))
		Expect(out).ToNot(HaveKey("a"))
	})
})

var _ = Describe("StopWatchdog", func() {
	It("closes the stop channel exactly once under concurrent callers", func() {
		// POST /api/settings routes to StopWatchdog whenever the new settings make
		// WatchdogShouldRun() false, so concurrent requests land here in parallel.
		// Before the mutex was taken, both could observe a non-nil watchdogStop and
		// close it twice, panicking with "close of closed channel".
		app := &Application{watchdogStop: make(chan bool, 1)}

		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				Expect(app.StopWatchdog()).To(Succeed())
			}()
		}
		wg.Wait()

		Expect(app.watchdogStop).To(BeNil())
	})

	It("is a no-op when the watchdog was never started", func() {
		app := &Application{}
		Expect(app.StopWatchdog()).To(Succeed())
		Expect(app.watchdogStop).To(BeNil())
	})
})

var _ = Describe("Watchdog config sync on runtime reload", func() {
	It("syncs concurrency_groups and pinned status after reload, edit, remove, and replace", func() {
		modelsPath := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())

		app := newApplication(&config.ApplicationConfig{
			Context:     context.Background(),
			SystemState: state,
		})
		wd := model.NewWatchDog(model.WithProcessManager(app.ModelLoader()))
		app.ModelLoader().SetWatchDog(wd)

		modelBPath := filepath.Join(modelsPath, "model-b.yaml")
		Expect(os.WriteFile(modelBPath, []byte(`
name: model-b
backend: llama-cpp
pinned: true
concurrency_groups:
  - gpu
`), 0o600)).To(Succeed())
		Expect(app.ModelConfigLoader().LoadModelConfigsFromPath(modelsPath)).To(Succeed())
		Expect(wd.GetModelGroups("model-b")).To(Equal([]string{"gpu"}))
		Expect(wd.IsModelPinned("model-b")).To(BeTrue())

		// Editing the YAML to drop both fields clears them from the watchdog on reload.
		Expect(os.WriteFile(modelBPath, []byte(`
name: model-b
backend: llama-cpp
pinned: false
`), 0o600)).To(Succeed())
		Expect(app.ModelConfigLoader().LoadModelConfigsFromPath(modelsPath)).To(Succeed())
		Expect(wd.GetModelGroups("model-b")).To(BeEmpty())
		Expect(wd.IsModelPinned("model-b")).To(BeFalse())

		pinned := true
		app.ModelConfigLoader().ReplaceModelConfigs([]config.ModelConfig{
			{Name: "model-a", Backend: "llama-cpp", ConcurrencyGroups: []string{"vram"}, Pinned: &pinned},
		})
		Expect(wd.GetModelGroups("model-a")).To(Equal([]string{"vram"}))
		Expect(wd.IsModelPinned("model-a")).To(BeTrue())

		app.ModelConfigLoader().RemoveModelConfig("model-a")
		Expect(wd.GetModelGroups("model-a")).To(BeEmpty())
		Expect(wd.IsModelPinned("model-a")).To(BeFalse())
	})
})
