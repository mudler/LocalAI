package gallery_test

import (
	"net/http"
	"net/http/httptest"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Gallery .ref URLs", func() {
	serveRefGallery := func(refBody string) (config.Gallery, *system.SystemState) {
		mux := http.NewServeMux()
		mux.HandleFunc("/index.yaml", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("- name: from-ref\n  backend: llama-cpp\n"))
		})
		mux.HandleFunc("/gallery.ref", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(refBody))
		})
		srv := httptest.NewServer(mux)
		DeferCleanup(srv.Close)

		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		return config.Gallery{Name: "refgal", URL: srv.URL + "/gallery.ref"}, state
	}

	It("lists models when the reference file ends with a newline", func() {
		g, state := serveRefGallery("index.yaml\n")

		models, _, err := gallery.AvailableGalleryModels([]config.Gallery{g}, state)
		Expect(err).ToNot(HaveOccurred())
		Expect(models).To(HaveLen(1))
		Expect(models[0].Name).To(Equal("from-ref"))
	})

	It("lists models when the reference file uses CRLF", func() {
		g, state := serveRefGallery("index.yaml\r\n")

		models, _, err := gallery.AvailableGalleryModels([]config.Gallery{g}, state)
		Expect(err).ToNot(HaveOccurred())
		Expect(models).To(HaveLen(1))
		Expect(models[0].Name).To(Equal("from-ref"))
	})

	It("still lists models when the reference file has no trailing newline", func() {
		g, state := serveRefGallery("index.yaml")

		models, _, err := gallery.AvailableGalleryModels([]config.Gallery{g}, state)
		Expect(err).ToNot(HaveOccurred())
		Expect(models).To(HaveLen(1))
		Expect(models[0].Name).To(Equal("from-ref"))
	})
})
