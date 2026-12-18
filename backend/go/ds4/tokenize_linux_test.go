//go:build linux

package main

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = Describe("tokenization on Linux", func() {
	It("hands the text to ds4 in a memfd, so nothing of it is written to disk", func() {
		tmp := GinkgoT().TempDir()
		log := filepath.Join(GinkgoT().TempDir(), "stub.log")
		b := NewDS4()
		DeferCleanup(func() { _ = b.Free() })
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_LOG": log}))).To(Succeed())
		// Set last: GinkgoT().TempDir() creates its directories in TMPDIR.
		GinkgoT().Setenv("TMPDIR", tmp)

		r, err := b.TokenizeString(&pb.PredictOptions{Prompt: "Hi"})
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Tokens).To(Equal([]int32{72, 105}))

		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("stdin /memfd:"))
		entries, err := os.ReadDir(tmp)
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})
})
