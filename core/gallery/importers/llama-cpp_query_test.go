package importers_test

import (
	"net/http"
	"net/http/httptest"

	. "github.com/mudler/LocalAI/core/gallery/importers"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Importing a GGUF URL that carries a query string", func() {
	It("is handled by the llama.cpp importer as a direct file", func() {
		// The importer probes the GGUF header over HTTP; a local server keeps
		// the spec off the network.
		srv := httptest.NewServer(http.NotFoundHandler())
		defer srv.Close()

		// The link Hugging Face's download button gives for a file.
		uri := srv.URL + "/owner/repo-GGUF/resolve/main/Model-Q8_0.gguf?download=true"
		details := Details{URI: uri}

		var matched Importer
		for _, imp := range Registry() {
			if imp.Match(details) {
				matched = imp
				break
			}
		}
		Expect(matched).ToNot(BeNil(), "no importer matched %s", uri)
		Expect(matched.Name()).To(Equal("llama-cpp"))

		cfg, err := matched.Import(details)
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.Name).To(Equal("Model-Q8_0.gguf"))
		Expect(cfg.Files).To(HaveLen(1))
		Expect(cfg.Files[0].URI).To(Equal(uri))
		Expect(cfg.Files[0].Filename).To(Equal("Model-Q8_0.gguf"))
	})
})
