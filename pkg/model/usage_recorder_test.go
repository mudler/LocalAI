package model_test

import (
	"sync"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeUsage struct {
	mu        sync.Mutex
	touched   []string
	forgotten []string
}

func (f *fakeUsage) Touch(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched = append(f.touched, name)
}

func (f *fakeUsage) Forget(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgotten = append(f.forgotten, name)
}

var _ = Describe("ModelLoader usage recorder", func() {
	var (
		ml *model.ModelLoader
		fu *fakeUsage
	)

	BeforeEach(func() {
		ss, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		ml = model.NewModelLoader(ss)
		fu = &fakeUsage{}
		ml.SetUsageRecorder(fu)
	})

	It("touches the model on every Load, even when the load fails", func() {
		// No backend is installed, so the load fails; the use still counts.
		_, err := ml.Load(model.WithModelID("m1"), model.WithBackendString("does-not-exist"), model.WithModel("m1.gguf"))
		Expect(err).To(HaveOccurred())
		_, err = ml.Load(model.WithModelID("m1"), model.WithBackendString("does-not-exist"), model.WithModel("m1.gguf"))
		Expect(err).To(HaveOccurred())
		Expect(fu.touched).To(Equal([]string{"m1", "m1"}))
	})

	It("forwards Forget", func() {
		ml.ForgetModelUsage("m1")
		Expect(fu.forgotten).To(Equal([]string{"m1"}))
	})

	It("works without a recorder", func() {
		ml.SetUsageRecorder(nil)
		ml.ForgetModelUsage("m1")
		_, err := ml.Load(model.WithModelID("m1"), model.WithBackendString("does-not-exist"), model.WithModel("m1.gguf"))
		Expect(err).To(HaveOccurred())
	})
})
