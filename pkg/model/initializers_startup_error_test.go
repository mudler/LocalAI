package model

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model/backendtest"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("gRPC backend startup and load errors", func() {
	It("reports a backend process exit and its stderr instead of only a readiness timeout", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		tmpDir := GinkgoT().TempDir()
		backendPath := filepath.Join(tmpDir, "failing-backend")
		Expect(os.WriteFile(backendPath, []byte("#!/bin/sh\necho 'dyld: Library not loaded: libprotobuf.33.dylib' >&2\nexit 42\n"), 0o700)).To(Succeed())

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: tmpDir}})
		options := NewOptions(
			WithGRPCAttempts(2),
			WithGRPCAttemptsDelay(1),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("failing", backendPath, options, "test-model", "test-model", "test.gguf")

		Expect(loaded).To(BeNil())
		Expect(err).To(MatchError(And(
			ContainSubstring("backend process exited with code 42"),
			ContainSubstring("dyld: Library not loaded: libprotobuf.33.dylib"),
		)))
	})

	It("reports backend stderr when startup readiness times out while the process is still running", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		tmpDir := GinkgoT().TempDir()
		backendDir := filepath.Join(tmpDir, "slow-vllm")
		Expect(backendtest.WriteBuild(backendDir, backendtest.Hang, "1", "")).To(Succeed())
		runFile := filepath.Join(backendDir, "run.sh")

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: tmpDir}})
		options := NewOptions(
			WithGRPCAttempts(2),
			WithGRPCAttemptsDelay(1),
			WithEnvVars(map[string]string{
				backendtest.StderrEnv: "Multi-thread loading shards: 2/10 [00:54<08:11]",
			}),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("vllm", runFile, options, "slow-model", "slow-model", "model")

		Expect(loaded).To(BeNil())
		Expect(err).To(MatchError(And(
			ContainSubstring("grpc service not ready"),
			ContainSubstring("Last stderr:"),
			ContainSubstring("Multi-thread loading shards: 2/10"),
		)))
	})

	It("captures backend stderr in LoadModel errors when the backend returns no success", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		tmpDir := GinkgoT().TempDir()
		backendDir := filepath.Join(tmpDir, "vllm-backend")
		Expect(backendtest.WriteBuild(backendDir, backendtest.LoadFail, "1", "")).To(Succeed())
		runFile := filepath.Join(backendDir, "run.sh")

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: tmpDir}})
		options := NewOptions(
			WithGRPCAttempts(10),
			WithGRPCAttemptsDelay(1),
			WithEnvVars(map[string]string{
				backendtest.StderrEnv:  "ImportError: libcudart.so.12: cannot open shared object file\nRuntimeError: Engine core initialization failed",
				backendtest.MessageEnv: "Engine core initialization failed. See root cause above.",
			}),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("vllm", runFile, options, "coder", "coder", "model")

		Expect(loaded).To(BeNil())
		Expect(err).To(MatchError(And(
			ContainSubstring("could not load model (no success): Engine core initialization failed. See root cause above."),
			ContainSubstring("Last stderr:"),
			ContainSubstring("ImportError: libcudart.so.12: cannot open shared object file"),
		)))
	})

	It("captures backend stderr when the backend process crashes mid-LoadModel RPC", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		tmpDir := GinkgoT().TempDir()
		backendDir := filepath.Join(tmpDir, "crash-backend")
		Expect(backendtest.WriteBuild(backendDir, backendtest.LoadCrash, "1", "")).To(Succeed())
		runFile := filepath.Join(backendDir, "run.sh")

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: tmpDir}})
		options := NewOptions(
			WithGRPCAttempts(10),
			WithGRPCAttemptsDelay(1),
			WithEnvVars(map[string]string{
				backendtest.StderrEnv: "CUDA out of memory. Tried to allocate 4.00 GiB",
			}),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("vllm", runFile, options, "crash-model", "crash-model", "model")

		Expect(loaded).To(BeNil())
		Expect(err).To(MatchError(And(
			ContainSubstring("could not load model:"),
			ContainSubstring("Last stderr:"),
			ContainSubstring("CUDA out of memory. Tried to allocate 4.00 GiB"),
		)))
	})

	It("recognizes an outdated backend from stderr even when the RPC message is generic", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		tmpDir := GinkgoT().TempDir()
		backendDir := filepath.Join(tmpDir, "llama-cpp")
		Expect(backendtest.WriteBuild(backendDir, backendtest.LoadFail, "1", "")).To(Succeed())
		runFile := filepath.Join(backendDir, "run.sh")

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: tmpDir}})
		options := NewOptions(
			WithGRPCAttempts(10),
			WithGRPCAttemptsDelay(1),
			WithEnvVars(map[string]string{
				backendtest.StderrEnv:  "llama_model_load: error loading model architecture: unknown model architecture: 'future-arch'\ncommon_init_from_params: failed to load model",
				backendtest.MessageEnv: "failed loading model",
			}),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("llama-cpp", runFile, options, "future", "future", "future.gguf")

		Expect(loaded).To(BeNil())
		Expect(OutdatedBackendOf(err)).To(Equal("llama-cpp"))
		Expect(err.Error()).To(ContainSubstring("unknown model architecture: 'future-arch'"))
	})

	It("omits captured stderr when backend output is hidden for zero-retention privacy", func() {
		if runtime.GOOS == "windows" {
			Skip("the fixture backend is a shell script, which Windows cannot execute")
		}
		tmpDir := GinkgoT().TempDir()
		backendDir := filepath.Join(tmpDir, "private-backend")
		Expect(backendtest.WriteBuild(backendDir, backendtest.LoadFail, "1", "")).To(Succeed())
		runFile := filepath.Join(backendDir, "run.sh")

		loader := NewModelLoader(&system.SystemState{Model: system.Model{ModelsPath: tmpDir}})
		release := loader.HideBackendOutput("private-model")
		defer release()

		options := NewOptions(
			WithGRPCAttempts(10),
			WithGRPCAttemptsDelay(1),
			WithEnvVars(map[string]string{
				backendtest.StderrEnv:  "sensitive-secret-token-from-stderr",
				backendtest.MessageEnv: "failed loading model",
			}),
			WithLoadGRPCLoadModelOpts(&pb.ModelOptions{}),
		)

		loaded, err := loader.spawnGRPCModel("vllm", runFile, options, "private-model", "private-model", "model")

		Expect(loaded).To(BeNil())
		Expect(err).To(MatchError("could not load model (no success): failed loading model"))
		Expect(err.Error()).NotTo(ContainSubstring("sensitive-secret-token-from-stderr"))
		Expect(err.Error()).NotTo(ContainSubstring("Last stderr:"))
	})

	It("keeps error wrapping intact and avoids duplicating stderr already in the error", func() {
		sentinel := errors.New("underlying rpc failure")
		wrapped := withBackendStderr(sentinel, "ImportError: missing lib")
		Expect(errors.Is(wrapped, sentinel)).To(BeTrue())
		Expect(wrapped.Error()).To(Equal("underlying rpc failure. Last stderr:\nImportError: missing lib"))

		Expect(withBackendStderr(sentinel, "")).To(BeIdenticalTo(sentinel))
		Expect(withBackendStderr(sentinel, "underlying rpc failure")).To(BeIdenticalTo(sentinel))
	})

	It("bounds readStderrTail to the last non-empty lines within maxBytes", func() {
		path := filepath.Join(GinkgoT().TempDir(), "stderr.log")
		var b strings.Builder
		b.WriteString(strings.Repeat("x", 200))
		b.WriteString("\nline-1\n\nline-2\n   \nline-3\nline-4\n")
		Expect(os.WriteFile(path, []byte(b.String()), 0o600)).To(Succeed())

		Expect(readStderrTail(path, 64, 2)).To(Equal("line-3\nline-4"))
		Expect(lastNonEmptyLine(path, 64)).To(Equal("line-4"))
	})
})
