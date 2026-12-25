package gallery

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// An entry with a url relative to its artifact is resolved against the
// unpacked copy, which a fetch replaces. A load that runs beside another one
// must not find that copy gone: the entry would leave the listing with no
// source failure, so nothing would keep it in the cached list either.
var _ = Describe("concurrent loads of an oci:// gallery", func() {
	BeforeEach(resetGalleryFailures)

	It("keeps every entry with a relative url", func() {
		srv, _, _ := ociRegistry()
		url := pushGalleryArtifact(srv.URL, "acme/models", galleryArtifactType, []ociGalleryFile{
			{title: "index.yaml", body: "- name: private-model\n  url: base/model.yaml\n"},
			{title: "base/model.yaml", body: "name: model\nconfig_file: |\n  backend: llama-cpp\n"},
		})

		// Every load fetches again, as after the cache expired.
		ttl := ociGalleryCacheTTL
		ociGalleryCacheTTL = 0
		DeferCleanup(func() { ociGalleryCacheTTL = ttl })

		models := filepath.Join(GinkgoT().TempDir(), "models")
		Expect(os.MkdirAll(models, 0o750)).To(Succeed())
		state, err := system.GetSystemState(system.WithModelPath(models))
		Expect(err).ToNot(HaveOccurred())
		galleries := []config.Gallery{{Name: "Premium models", URL: url}}

		var lost atomic.Int64
		var wg sync.WaitGroup
		deadline := time.Now().Add(5 * time.Second)
		for range 8 {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				for i := 0; i < 40 && time.Now().Before(deadline); i++ {
					ForgetGalleryIndexes()
					listed, failures, err := AvailableGalleryModels(galleries, state)
					Expect(err).ToNot(HaveOccurred())
					Expect(failures).To(BeEmpty())
					if listed.FindByName("private-model") == nil {
						lost.Add(1)
					}
				}
			}()
		}
		wg.Wait()
		Expect(lost.Load()).To(BeZero(), "loads that silently lost the entry")
	})
})
