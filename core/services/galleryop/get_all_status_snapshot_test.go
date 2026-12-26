package galleryop_test

import (
	"encoding/json"
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/galleryop"
)

// GET /models/jobs and GET /backends/jobs encode the result of GetAllStatus
// after the service lock is released, while install workers keep writing
// progress. GetAllStatus must hand out a snapshot, not the live map, or the
// encoder iterates a map that another goroutine writes to.
var _ = Describe("GalleryService.GetAllStatus", func() {
	It("returns a snapshot that later status writes do not change", func() {
		svc := galleryop.NewGalleryService(&config.ApplicationConfig{}, nil)
		svc.UpdateStatus("job-a", &galleryop.OpStatus{Message: "downloading", Progress: 10})

		all := svc.GetAllStatus()
		Expect(all).To(HaveLen(1))

		svc.UpdateStatus("job-b", &galleryop.OpStatus{Message: "downloading"})
		svc.UpdateNodeProgress("job-a", "node-1", galleryop.NodeProgress{NodeID: "node-1", Percentage: 50})

		Expect(all).To(HaveLen(1))
		Expect(all).NotTo(HaveKey("job-b"))
		Expect(all["job-a"].Progress).To(Equal(10.0))
		Expect(all["job-a"].Nodes).To(BeEmpty())
		Expect(svc.GetAllStatus()).To(HaveLen(2))
	})

	It("can be encoded while progress is being written", func() {
		svc := galleryop.NewGalleryService(&config.ApplicationConfig{}, nil)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 2000 {
				id := fmt.Sprintf("job-%d", i%50)
				svc.UpdateStatus(id, &galleryop.OpStatus{Message: "downloading", Progress: float64(i)})
				svc.UpdateNodeProgress(id, "node-1", galleryop.NodeProgress{NodeID: "node-1", Percentage: float64(i)})
			}
		}()
		for range 500 {
			_, err := json.Marshal(svc.GetAllStatus())
			Expect(err).NotTo(HaveOccurred())
		}
		wg.Wait()
	})
})
