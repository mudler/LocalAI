package galleryop_test

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/galleryop"
)

// A model imported from a URL or URI is installed under a name the importer
// derived, and no gallery has an entry of that name. Retrying has to replay the
// request the op was enqueued with, not look the name up again.
var _ = Describe("Stored install request of a model operation", func() {
	var (
		svc     *galleryop.GalleryService
		cache   *galleryop.OpCache
		element gallery.ModelConfig
	)

	enqueue := func(id string) {
		svc.EnqueueModelOp(galleryop.ManagementOp[gallery.GalleryModel, gallery.ModelConfig]{
			ID:                 id,
			GalleryElementName: "Qwen4-35B-A3B-Q8_0",
			GalleryElement:     &element,
			Variant:            "q8",
			Req:                gallery.GalleryModel{Overrides: map[string]any{"context_size": 4096}},
			BackendGalleries:   []config.Gallery{{Name: "backends"}},
		})
	}

	BeforeEach(func() {
		svc = galleryop.NewGalleryService(&config.ApplicationConfig{}, nil)
		cache = galleryop.NewOpCache(svc)
		element = gallery.ModelConfig{Name: "Qwen4-35B-A3B-Q8_0", Files: []gallery.File{{URI: "https://example.test/q.gguf", Filename: "q.gguf"}}}
	})

	It("returns the request of a failed install, as it was asked", func() {
		enqueue("job-failed")
		svc.UpdateStatus("job-failed", &galleryop.OpStatus{Error: errors.New("boom"), Processed: true})

		req, ok := svc.RetryRequest("job-failed")
		Expect(ok).To(BeTrue())
		Expect(req.GalleryElementName).To(Equal("Qwen4-35B-A3B-Q8_0"))
		Expect(req.GalleryElement).NotTo(BeNil())
		Expect(req.GalleryElement.Files[0].URI).To(Equal("https://example.test/q.gguf"))
		Expect(req.Variant).To(Equal("q8"))
		Expect(req.Req.Overrides).To(HaveKeyWithValue("context_size", 4096))
		Expect(req.BackendGalleries).To(HaveLen(1))
		Expect(req.Context).To(BeNil())
	})

	It("has nothing to retry for an install that has not failed", func() {
		enqueue("job-running")
		_, ok := svc.RetryRequest("job-running")
		Expect(ok).To(BeFalse())
	})

	It("forgets the request of an install that succeeded", func() {
		enqueue("job-ok")
		svc.UpdateStatus("job-ok", &galleryop.OpStatus{Processed: true, Message: galleryop.MessageCompleted})
		_, ok := svc.RetryRequest("job-ok")
		Expect(ok).To(BeFalse())
	})

	It("forgets the request once the failed op is dismissed", func() {
		enqueue("job-dismissed")
		svc.UpdateStatus("job-dismissed", &galleryop.OpStatus{Error: errors.New("boom"), Processed: true})
		cache.DeleteUUID("job-dismissed")
		_, ok := svc.RetryRequest("job-dismissed")
		Expect(ok).To(BeFalse())
	})

	It("has nothing for an op from before requests were kept", func() {
		svc.UpdateStatus("job-old", &galleryop.OpStatus{Error: errors.New("boom"), Processed: true})
		_, ok := svc.RetryRequest("job-old")
		Expect(ok).To(BeFalse())
	})
})
