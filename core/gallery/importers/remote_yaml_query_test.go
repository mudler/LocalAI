package importers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/mudler/LocalAI/core/gallery/importers"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("DiscoverModelConfig with a remote YAML URL", func() {
	It("reads the config when the URL carries a query string", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("name: remote-yaml-model\ndescription: served over http\nbackend: llama-cpp\n"))
		}))
		defer srv.Close()

		modelConfig, err := importers.DiscoverModelConfig(srv.URL+"/owner/repo/resolve/main/model.yaml?download=true", json.RawMessage(`{}`))
		Expect(err).ToNot(HaveOccurred())
		Expect(modelConfig.Name).To(Equal("remote-yaml-model"))
		Expect(modelConfig.Description).To(Equal("served over http"))
	})
})
