package model

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A backend keeps its environment on the backends volume across image
// upgrades. When that environment no longer fits the new image the load fails
// with an error that says nothing about the upgrade (#10720), so the loader
// adds what it knows: which LocalAI version installed the backend.
var _ = Describe("load failure hint for a backend installed by another LocalAI version", func() {
	var (
		backendDir string
		runFile    string
		cause      error
	)

	writeMetadata := func(content string) {
		GinkgoHelper()
		Expect(os.WriteFile(filepath.Join(backendDir, "metadata.json"), []byte(content), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		saved := runningLocalAIVersion
		DeferCleanup(func() { runningLocalAIVersion = saved })
		runningLocalAIVersion = func() string { return "v4.6.2" }

		backendDir = filepath.Join(GinkgoT().TempDir(), "cuda13-vllm")
		Expect(os.MkdirAll(backendDir, 0o755)).To(Succeed())
		runFile = filepath.Join(backendDir, "run.sh")
		Expect(os.WriteFile(runFile, []byte("#!/bin/sh\nexit 1\n"), 0o700)).To(Succeed())
		cause = errors.New("could not load model (no success): Engine core initialization failed")
	})

	It("names both versions and the reinstall command, and keeps the cause", func() {
		writeMetadata(`{"name":"cuda13-vllm","localai_version":"v4.6.0"}`)

		err := withInstalledVersionHint("vllm", runFile, cause)

		Expect(errors.Is(err, cause)).To(BeTrue())
		Expect(err).To(MatchError(And(
			ContainSubstring("Engine core initialization failed"),
			ContainSubstring("installed by LocalAI v4.6.0"),
			ContainSubstring("this is LocalAI v4.6.2"),
			ContainSubstring("local-ai backends install cuda13-vllm"),
		)))
	})

	It("keeps a backend-outdated error recognisable", func() {
		writeMetadata(`{"localai_version":"v4.6.0"}`)
		outdated := outdatedBackend("llama-cpp", errors.New("unknown model architecture: 'foo'"))

		err := withInstalledVersionHint("llama-cpp", runFile, outdated)

		Expect(OutdatedBackendOf(err)).To(Equal("llama-cpp"))
	})

	DescribeTable("adds nothing when the versions cannot be compared or match",
		func(metadata string, running string, writeRunFile bool) {
			if metadata != "" {
				writeMetadata(metadata)
			}
			runningLocalAIVersion = func() string { return running }
			uri := runFile
			if !writeRunFile {
				uri = "127.0.0.1:50051"
			}

			Expect(withInstalledVersionHint("vllm", uri, cause)).To(BeIdenticalTo(cause))
		},
		Entry("same version", `{"localai_version":"v4.6.2"}`, "v4.6.2", true),
		Entry("backend installed before the version was recorded", `{"name":"cuda13-vllm"}`, "v4.6.2", true),
		Entry("no metadata file", "", "v4.6.2", true),
		Entry("unreadable metadata", `{not json`, "v4.6.2", true),
		Entry("source build with no version", `{"localai_version":"v4.6.0"}`, "", true),
		Entry("backend reached by address", `{"localai_version":"v4.6.0"}`, "v4.6.2", false),
	)

	It("returns nil for a successful load", func() {
		writeMetadata(`{"localai_version":"v4.6.0"}`)
		Expect(withInstalledVersionHint("vllm", runFile, nil)).To(Succeed())
	})

	It("is added to a real load failure of a backend process", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		writeMetadata(`{"localai_version":"v4.6.0"}`)
		Expect(os.WriteFile(runFile, []byte("#!/bin/sh\necho 'RuntimeError: Engine core initialization failed' >&2\nexit 1\n"), 0o700)).To(Succeed())

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: GinkgoT().TempDir()}})
		options := NewOptions(
			WithGRPCAttempts(2),
			WithGRPCAttemptsDelay(1),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("vllm", runFile, options, "coder", "coder", "model")

		Expect(loaded).To(BeNil())
		Expect(err).To(MatchError(And(
			ContainSubstring("Engine core initialization failed"),
			ContainSubstring("installed by LocalAI v4.6.0"),
		)))
	})
})
