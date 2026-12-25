package main

import (
	"os"
	"path/filepath"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The backend does not drive Strata's DeepSeek V4.1 engine (the model was
// removed in v0.2.15 and is back since v0.2.39 as strata-dsv41), so it refuses
// the family at load, before it looks for an engine or a pack.
var _ = Describe("deepseek41 family", func() {
	It("is refused with a clear error", func() {
		dir := GinkgoT().TempDir()
		exe := filepath.Join(dir, "engine")
		Expect(os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		_, err := parseLoad(&pb.ModelOptions{ModelFile: dir, Options: []string{"engine_path:" + exe, "family:deepseek41"}})
		Expect(err).To(MatchError(ContainSubstring("removed DeepSeek V4.1")))
	})

	It("names qwen as the only family for other values", func() {
		_, err := parseLoad(&pb.ModelOptions{Options: []string{"family:llama"}})
		Expect(err).To(MatchError(ContainSubstring("must be qwen")))
	})
})
