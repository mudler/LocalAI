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
		defer cancel()
		go superviseProcess(ctx, "llama-cpp-rpc-server", func(ctx context.Context) *exec.Cmd {
			path, argv, env := llamaCPPRPCStart("linux", runFile, []string{"--port", "50052"}, os.Environ())
			cmd := exec.CommandContext(ctx, path, argv[1:]...)
			cmd.Env = env
			return cmd
		})

		Eventually(func() string {
			b, _ := os.ReadFile(marker)
			return string(b)
		}, "5s", "50ms").Should(Equal(llamaCPPRPCBinaryName + "\n"))
	})
})
