package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("superviseProcess", func() {
	It("starts the RPC server through run.sh, keeping LLAMACPP_BINARY", func() {
		Expect(startedUnderSupervision()).To(Equal(llamaCPPRPCBinaryName + "\n"))
	})

	It("lets the environment that build sets win over the worker's own", func() {
		prev, had := os.LookupEnv("LLAMACPP_BINARY")
		Expect(os.Setenv("LLAMACPP_BINARY", "llama-cpp-cpu-all")).To(Succeed())
		DeferCleanup(func() {
			if had {
				_ = os.Setenv("LLAMACPP_BINARY", prev)
			} else {
				_ = os.Unsetenv("LLAMACPP_BINARY")
			}
		})
		Expect(startedUnderSupervision()).To(Equal(llamaCPPRPCBinaryName + "\n"))
	})
})

// startedUnderSupervision runs the command of llamaCPPRPCStart under
// superviseProcess, with a run.sh like the backend's, and returns the name of
// the binary that started.
func startedUnderSupervision() string {
	if runtime.GOOS == "windows" {
		Skip("run.sh is a shell script")
	}
	dir := GinkgoT().TempDir()
	marker := filepath.Join(dir, "started")
	runFile := filepath.Join(dir, "run.sh")
	// Like the backend's run.sh: LLAMACPP_BINARY picks the binary, else the gRPC server.
	Expect(os.WriteFile(runFile, []byte("#!/bin/sh\nexec \"$(dirname \"$0\")/${LLAMACPP_BINARY:-llama-cpp-cpu-all}\" \"$@\"\n"), 0o755)).To(Succeed())
	for _, name := range []string{"llama-cpp-cpu-all", llamaCPPRPCBinaryName} {
		stub := "#!/bin/sh\necho " + name + " > " + marker + "\nexec sleep 30\n"
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(stub), 0o755)).To(Succeed())
	}

	ctx, cancel := context.WithCancel(context.Background())
	DeferCleanup(cancel)
	go superviseProcess(ctx, "llama-cpp-rpc-server", func(ctx context.Context) *exec.Cmd {
		path, argv, env := llamaCPPRPCStart("linux", runFile, []string{"--port", "50052"}, os.Environ())
		cmd := exec.CommandContext(ctx, path, argv[1:]...)
		cmd.Env = env
		return cmd
	})

	var started string
	Eventually(func() string {
		b, _ := os.ReadFile(marker)
		started = string(b)
		return started
	}, "5s", "50ms").ShouldNot(BeEmpty())
	return started
}
