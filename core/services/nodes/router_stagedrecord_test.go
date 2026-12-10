// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"os"
	"path/filepath"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type stagedRecordingRouter struct {
	fakeModelRouter
	got map[string][]string
}

func (r *stagedRecordingRouter) RecordStagedFiles(_ context.Context, nodeID, model string, files []string) error {
	r.got[nodeID+" "+model] = files
	return nil
}

var _ = Describe("The files a router stages to a node", func() {
	It("records them, so the node is answered about them later", func() {
		dir := GinkgoT().TempDir()
		weights := filepath.Join(dir, "models", "weights.gguf")
		Expect(os.MkdirAll(filepath.Dir(weights), 0o750)).To(Succeed())
		Expect(os.WriteFile(weights, []byte("weights"), 0o600)).To(Succeed())
		registry := &stagedRecordingRouter{got: map[string][]string{}}
		router := &SmartRouter{fileStager: &fakeFileStager{}, stagingTracker: NewStagingTracker(), registry: registry}

		_, err := router.stageModelFiles(context.Background(), &BackendNode{ID: "n1", Name: "n1"},
			&pb.ModelOptions{Model: "weights.gguf", ModelFile: weights}, "m")
		Expect(err).ToNot(HaveOccurred())
		Expect(registry.got).To(Equal(map[string][]string{"n1 m": {"weights.gguf"}}))
	})
})
