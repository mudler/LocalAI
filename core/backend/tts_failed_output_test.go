package backend_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	grpcPkg "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	ggrpc "google.golang.org/grpc"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// failingTTSBackend writes an empty output, as the distributed fetch of a
// failed synthesis does, and then reports the failure.
type failingTTSBackend struct {
	grpcPkg.Backend
	result *pb.Result
	err    error
}

func (b *failingTTSBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *failingTTSBackend) IsBusy() bool                              { return false }

func (b *failingTTSBackend) TTS(_ context.Context, in *pb.TTSRequest, _ ...ggrpc.CallOption) (*pb.Result, error) {
	if err := os.WriteFile(in.GetDst(), nil, 0o600); err != nil {
		return nil, err
	}
	return b.result, b.err
}

var _ = Describe("ModelTTS output of a failed synthesis", func() {
	run := func(b *failingTTSBackend) string {
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://failing-tts", b), nil
		})
		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		appCfg.GeneratedContentDir = GinkgoT().TempDir()

		path, _, err := backend.ModelTTS(context.Background(), "hello", "", "", "", nil, loader, appCfg, identityModelCfg())
		Expect(err).To(HaveOccurred())
		Expect(path).To(BeEmpty())
		return filepath.Join(appCfg.GeneratedContentDir, "audio")
	}

	It("removes the output when the backend reports a failure", func() {
		dir := run(&failingTTSBackend{result: &pb.Result{Success: false, Message: "no voice"}})
		Expect(os.ReadDir(dir)).To(BeEmpty())
	})

	It("removes the output when the call fails", func() {
		dir := run(&failingTTSBackend{err: errors.New("backend gone")})
		Expect(os.ReadDir(dir)).To(BeEmpty())
	})
})
