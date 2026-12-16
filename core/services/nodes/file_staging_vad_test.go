// SPDX-License-Identifier: MIT

package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type vadStagingBackend struct {
	grpc.Backend
	call func(context.Context, *pb.VADRequest, ...ggrpc.CallOption) (*pb.VADResponse, error)
}

func (b *vadStagingBackend) VAD(ctx context.Context, in *pb.VADRequest, opts ...ggrpc.CallOption) (*pb.VADResponse, error) {
	return b.call(ctx, in, opts...)
}

var _ = Describe("FileStagingClient VAD", func() {
	It("stages an uploaded file and releases it after the backend returns", func() {
		ctx := context.WithValue(context.Background(), struct{}{}, "request-context")
		root := GinkgoT().TempDir()
		source := filepath.Join(root, "frontend", "clip.wav")
		audio := []byte("RIFF\x00\x01\x02\xffWAVEtest audio")
		Expect(os.MkdirAll(filepath.Dir(source), 0750)).To(Succeed())
		Expect(os.WriteFile(source, audio, 0600)).To(Succeed())
		stager := &diarizationStager{root: filepath.Join(root, "worker")}
		request := &pb.VADRequest{Dst: source, ModelIdentity: "vad-model"}
		original := proto.Clone(request)
		response := &pb.VADResponse{Segments: []*pb.VADSegment{{Start: 0.1, End: 0.4}}}
		option := ggrpc.WaitForReady(true)
		backend := &vadStagingBackend{call: func(gotCtx context.Context, in *pb.VADRequest, opts ...ggrpc.CallOption) (*pb.VADResponse, error) {
			Expect(gotCtx).To(Equal(ctx))
			Expect(opts).To(Equal([]ggrpc.CallOption{option}))
			Expect(in).NotTo(BeIdenticalTo(request))
			Expect(stager.ensureCalls).To(HaveLen(1))
			staged := stager.ensureCalls[0]
			Expect(staged.nodeID).To(Equal("worker-1"))
			Expect(staged.localPath).To(Equal(source))
			Expect(in.Dst).To(Equal(filepath.Join(stager.root, staged.key)))
			Expect(in.GetAudio()).To(BeEmpty())
			contents, err := os.ReadFile(in.Dst)
			Expect(err).NotTo(HaveOccurred())
			Expect(contents).To(Equal(audio))
			Expect(stager.releasedKeys).To(BeEmpty())
			return response, nil
		}}
		result, err := NewFileStagingClient(backend, stager, "worker-1").VAD(ctx, request, option)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(BeIdenticalTo(response))
		Expect(proto.Equal(request, original)).To(BeTrue())
		Expect(stager.releasedKeys).To(Equal([]string{stager.ensureCalls[0].key}))
	})

	It("forwards sample audio without staging", func() {
		stager := &lifecycleStager{}
		called := false
		backend := &vadStagingBackend{call: func(_ context.Context, in *pb.VADRequest, _ ...ggrpc.CallOption) (*pb.VADResponse, error) {
			called = true
			Expect(in.GetAudio()).To(Equal([]float32{0.5, -0.25}))
			Expect(in.GetDst()).To(BeEmpty())
			return &pb.VADResponse{}, nil
		}}
		request := &pb.VADRequest{Audio: []float32{0.5, -0.25}}
		original := proto.Clone(request)
		_, err := NewFileStagingClient(backend, stager, "worker-1").VAD(context.Background(), request)
		Expect(err).NotTo(HaveOccurred())
		Expect(called).To(BeTrue())
		Expect(stager.ensureCalls).To(BeEmpty())
		Expect(proto.Equal(request, original)).To(BeTrue())
	})

	It("does not call the backend when staging fails", func(ctx SpecContext) {
		failure := errors.New("upload failed")
		stager := &lifecycleStager{ensureErr: failure}
		called := false
		backend := &vadStagingBackend{call: func(context.Context, *pb.VADRequest, ...ggrpc.CallOption) (*pb.VADResponse, error) {
			called = true
			return &pb.VADResponse{}, nil
		}}
		request := &pb.VADRequest{Dst: filepath.Join(GinkgoT().TempDir(), "clip.wav")}
		original := proto.Clone(request)
		result, err := NewFileStagingClient(backend, stager, "worker-1").VAD(ctx, request)
		Expect(err).To(MatchError(ContainSubstring("staging audio for VAD")))
		Expect(errors.Is(err, failure)).To(BeTrue())
		Expect(result).To(BeNil())
		Expect(called).To(BeFalse())
		Expect(proto.Equal(request, original)).To(BeTrue())
		Expect(stager.ensureCalls).To(HaveLen(1))
		Expect(stager.releasedKeys).To(Equal([]string{stager.ensureCalls[0].key}))
	})
})
