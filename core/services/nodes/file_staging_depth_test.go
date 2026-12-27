// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"net"
	"os"
	"path/filepath"

	grpc "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
)

type depthExportBackend struct {
	grpc.Backend
	dst     string
	outside bool
}

func (b *depthExportBackend) Depth(_ context.Context, in *pb.DepthRequest, _ ...ggrpc.CallOption) (*pb.DepthResponse, error) {
	b.dst = in.Dst
	if b.outside {
		return &pb.DepthResponse{ExportPaths: []string{in.Dst + "/../other.glb"}}, nil
	}
	glb := filepath.Join(in.Dst, "pointcloud.glb")
	colmap := filepath.Join(in.Dst, "colmap")
	if err := os.MkdirAll(colmap, 0o750); err != nil {
		return nil, err
	}
	if err := os.WriteFile(glb, []byte("glTF"), 0o600); err != nil {
		return nil, err
	}
	for _, name := range []string{"cameras.bin", "images.bin", "points3D.bin"} {
		if err := os.WriteFile(filepath.Join(colmap, name), []byte(name), 0o600); err != nil {
			return nil, err
		}
	}
	return &pb.DepthResponse{ExportPaths: []string{glb, colmap}}, nil
}

var _ = Describe("Depth export staging", func() {
	var (
		staging, frontend string
		backend           *depthExportBackend
		client            *FileStagingClient
	)

	BeforeEach(func() {
		staging = GinkgoT().TempDir()
		frontend = GinkgoT().TempDir()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		server, err := StartFileTransferServerWithListener(listener, staging, GinkgoT().TempDir(), GinkgoT().TempDir(), "secret", 0)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(ShutdownFileTransferServer, server)
		stager := NewHTTPFileStager(func(string) (string, error) { return listener.Addr().String(), nil }, "secret", DirectWorkerNetDialer())
		backend = &depthExportBackend{}
		client = NewFileStagingClient(backend, stager, "node-1")
	})

	It("fetches file and directory exports and removes them from the worker", func() {
		request := &pb.DepthRequest{Dst: frontend, Exports: []string{"glb", "colmap"}}
		response, err := client.Depth(context.Background(), request)
		Expect(err).NotTo(HaveOccurred())

		Expect(backend.dst).To(HavePrefix(filepath.Join(staging, "ephemeral")))
		Expect(request.Dst).To(Equal(frontend))
		Expect(response.ExportPaths).To(Equal([]string{filepath.Join(frontend, "pointcloud.glb"), filepath.Join(frontend, "colmap")}))
		Expect(os.ReadFile(filepath.Join(frontend, "pointcloud.glb"))).To(Equal([]byte("glTF")))
		for _, name := range []string{"cameras.bin", "images.bin", "points3D.bin"} {
			Expect(os.ReadFile(filepath.Join(frontend, "colmap", name))).To(Equal([]byte(name)))
		}
		Expect(backend.dst).NotTo(BeAnExistingFile())
	})

	It("refuses an export the worker reports outside its directory", func() {
		backend.outside = true
		_, err := client.Depth(context.Background(), &pb.DepthRequest{Dst: frontend, Exports: []string{"glb"}})
		Expect(err).To(MatchError(ContainSubstring("outside the export directory")))
		Expect(os.ReadDir(frontend)).To(BeEmpty())
	})
})
