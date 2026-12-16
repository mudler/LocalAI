package galleryop

import (
	"github.com/mudler/LocalAI/core/gallery"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("file positions of an operation", func() {
	It("places a known file by its name, whatever the path the downloader reports", func() {
		p := newFilePositions([]gallery.File{{Filename: "a.gguf"}, {Filename: "dir/b.gguf"}, {Filename: "c.gguf"}})
		index, count := p.of("/models/dir/b.gguf.partial")
		Expect([]int{index, count}).To(Equal([]int{2, 3}))
		index, count = p.of("/models/c.gguf")
		Expect([]int{index, count}).To(Equal([]int{3, 3}))
	})

	It("numbers files in the order they start when the list is not known", func() {
		p := newFilePositions(nil)
		index, count := p.of("/models/x.bin.partial")
		Expect([]int{index, count}).To(Equal([]int{1, 0}))
		index, _ = p.of("/models/y.bin.partial")
		Expect(index).To(Equal(2))
		index, _ = p.of("/models/x.bin")
		Expect(index).To(Equal(1), "a file already seen keeps its place")
	})

	It("reports nothing without a file name", func() {
		index, count := newFilePositions(nil).of("")
		Expect([]int{index, count}).To(Equal([]int{0, 0}))
	})
})
