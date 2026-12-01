package nodes

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("estimateModelVRAM", func() {
	It("sizes a model from its local weight file", func() {
		// A sparse file: the estimate comes from its size, no GGUF header needed.
		const gib = int64(1) << 30
		path := filepath.Join(GinkgoT().TempDir(), "model.gguf")
		f, err := os.Create(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Truncate(4 * gib)).To(Succeed())
		Expect(f.Close()).To(Succeed())

		router := NewSmartRouter(&fakeModelRouter{}, SmartRouterOptions{})
		est := router.estimateModelVRAM(context.Background(), &pb.ModelOptions{ModelFile: path, ContextSize: 2048})

		Expect(est).To(BeNumerically(">=", uint64(4*gib)))
	})

	It("sizes the KV cache with the model's cache types", func() {
		const gib = int64(1) << 30
		path := filepath.Join(GinkgoT().TempDir(), "model.gguf")
		f, err := os.Create(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Truncate(4 * gib)).To(Succeed())
		Expect(f.Close()).To(Succeed())

		router := NewSmartRouter(&fakeModelRouter{}, SmartRouterOptions{})
		f16 := router.estimateModelVRAM(context.Background(), &pb.ModelOptions{ModelFile: path, ContextSize: 32768})
		q4 := router.estimateModelVRAM(context.Background(), &pb.ModelOptions{
			ModelFile: path, ContextSize: 32768, CacheTypeKey: "q4_0", CacheTypeValue: "q4_0",
		})

		Expect(q4).To(BeNumerically(">", 0))
		Expect(q4).To(BeNumerically("<", f16))
	})
})
