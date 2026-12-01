package gallery

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The loader explains a failed load after an image upgrade by comparing the
// LocalAI version that installed a backend with the running one (#10720). The
// gallery writes that version and the loader reads it, so the test checks the
// round trip through metadata.json rather than the struct alone.
var _ = Describe("backend metadata records the installing LocalAI version", func() {
	var savedVersion string

	BeforeEach(func() {
		savedVersion = internal.Version
		DeferCleanup(func() { internal.Version = savedVersion })
	})

	It("writes the running version where the loader reads it", func() {
		internal.Version = "v9.8.7"
		srv, _, _ := ociRegistry()
		backendsDir := GinkgoT().TempDir()
		systemState, err := system.GetSystemState(system.WithBackendPath(backendsDir))
		Expect(err).ToNot(HaveOccurred())
		ml := model.NewModelLoader(systemState)

		host, _ := pushBackendImage(srv.URL, "acme/backend", "v1", "#!/bin/sh\necho v1\n")
		Expect(InstallBackend(context.Background(), systemState, ml, &GalleryBackend{
			Metadata: Metadata{Name: "acme-backend"},
			URI:      "oci://" + host + "/acme/backend:v1",
		}, nil, false)).To(Succeed())

		dir := filepath.Join(backendsDir, "acme-backend")
		meta, err := readBackendMetadata(dir)
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.LocalAIVersion).To(Equal("v9.8.7"))
		Expect(model.InstalledLocalAIVersion(dir)).To(Equal("v9.8.7"))
	})
})
