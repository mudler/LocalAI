package monitoring

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	process "github.com/mudler/go-processmanager"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("BackendMonitorService", func() {
	var (
		cmd *exec.Cmd
		bms *BackendMonitorService
	)

	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "my-model.yaml"),
			[]byte("name: my-model\nbackend: llama-cpp\nparameters:\n  model: weights.gguf\n"), 0o600)).To(Succeed())

		cl := config.NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())

		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		ml := model.NewModelLoader(state)

		// A live process standing in for the backend, reachable at an
		// address where nothing answers gRPC, so Status fails and the
		// service has to fall back to sampling the process.
		cmd = exec.Command("sleep", "30")
		Expect(cmd.Start()).To(Succeed())
		p := process.New()
		p.PID = strconv.Itoa(cmd.Process.Pid)

		l, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		addr := l.Addr().String()
		Expect(l.Close()).To(Succeed())

		store := model.NewInMemoryModelStore()
		// The loader keys a running backend by the model's ID (its name).
		// It passed its last health check; only the Status call fails.
		m := model.NewModel("my-model", addr, p)
		m.MarkHealthy()
		store.Set("my-model", m)
		ml.SetModelStore(store)

		bms = NewBackendMonitorService(ml, cl, &config.ApplicationConfig{})
	})

	AfterEach(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	It("samples the backend process of a named model when status RPC fails", func() {
		resp, err := bms.SampleLocalBackendProcess("my-model")
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.MemoryInfo).ToNot(BeNil())
		Expect(resp.MemoryInfo.RSS).To(BeNumerically(">", 0))
	})

	It("falls back to the process sample from CheckAndSample", func() {
		status, err := bms.CheckAndSample("my-model")
		Expect(err).ToNot(HaveOccurred())
		Expect(status.State).To(Equal(proto.StatusResponse_ERROR))
		Expect(status.Memory.Breakdown["gopsutil-RSS"]).To(BeNumerically(">", 0))
	})
})
