// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The size a worker admits a model with", func() {
	It("covers every file the staging sends", func() {
		stager := &fakeFileStager{}
		root := GinkgoT().TempDir()
		write := func(rel string, size int) string {
			GinkgoHelper()
			p := filepath.Join(root, filepath.FromSlash(rel))
			Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
			Expect(os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o644)).To(Succeed())
			return p
		}
		onnx := write("voice/model.onnx", 1)
		write("voice/model.onnx.json", 10)
		write("voice/tokens.txt", 100)
		write("voice/data/lang/it", 1000)
		write("voice/data/lang/it.sha256", 7) // a sidecar is never sent
		write("shared/vae.bin", 10000)
		inDir := write("dir/weights.onnx", 100000)
		write("dir/weights.onnx.json", 200000)
		adapter := write("lora/a.bin", 3)
		declared := write("voice/declared.bin", 30)

		router := &SmartRouter{fileStager: stager, stagingTracker: NewStagingTracker(),
			modelFiles: func(string) []string { return []string{onnx, declared} }}
		opts := &pb.ModelOptions{
			Model:        "voice/model.onnx",
			ModelFile:    onnx,
			Tokenizer:    onnx, // named twice, sent once
			DraftModel:   filepath.Dir(inDir),
			LoraAdapters: []string{adapter},
			Options:      []string{"tokens:tokens.txt", "data_dir:data", "threads:4"},
			Overrides:    []string{"vae_path:shared/vae.bin"},
		}

		admitted := router.stagingPayloadBytes("m", opts)
		_, err := router.stageModelFiles(context.Background(), &BackendNode{ID: "n", Name: "n"}, opts, "m")
		Expect(err).ToNot(HaveOccurred())

		sent := map[string]int64{}
		for _, c := range stager.ensureCalls {
			info, err := os.Stat(c.localPath)
			Expect(err).ToNot(HaveOccurred())
			sent[c.localPath] = info.Size()
		}
		var total int64
		for _, size := range sent {
			total += size
		}
		Expect(total).To(BeNumerically("==", 1+10+100+1000+10000+100000+200000+3+30))
		Expect(admitted).To(Equal(total))
	})
})

var _ = Describe("The files of a directory that is staged", func() {
	It("include what comes after a subdirectory that cannot be read", func() {
		if os.Geteuid() == 0 {
			Skip("root reads every directory")
		}
		dir := GinkgoT().TempDir()
		locked := filepath.Join(dir, "a-locked")
		Expect(os.Mkdir(locked, 0o000)).To(Succeed())
		DeferCleanup(os.Chmod, locked, os.FileMode(0o755))
		after := filepath.Join(dir, "b.bin")
		Expect(os.WriteFile(after, []byte("x"), 0o644)).To(Succeed())

		files, err := stageableFiles(dir)
		Expect(err).To(HaveOccurred())
		Expect(files).To(Equal([]string{after}))
	})
})
