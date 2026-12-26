package openai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ListModelsEndpoint model objects", func() {
	It("carries the created and owned_by fields of the OpenAI model object", func() {
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		ml := model.NewModelLoader(st)
		bcl := config.NewModelConfigLoader(dir)
		path := filepath.Join(dir, "m.yaml")
		Expect(os.WriteFile(path, []byte("name: m\nbackend: stub\n"), 0o600)).To(Succeed())
		Expect(bcl.ReadModelConfig(path)).To(Succeed())

		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodGet, "/v1/models", nil), rec)
		Expect(ListModelsEndpoint(bcl, ml, config.NewApplicationConfig())(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))

		var resp struct {
			Data []map[string]any `json:"data"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Data).To(HaveLen(1))
		m := resp.Data[0]
		Expect(m).To(HaveKeyWithValue("id", "m"))
		Expect(m).To(HaveKeyWithValue("object", "model"))
		Expect(m).To(HaveKey("created"))
		Expect(m["created"]).To(BeNumerically(">", 0))
		Expect(m).To(HaveKey("owned_by"))
		Expect(m["owned_by"]).To(BeAssignableToTypeOf(""))
		Expect(m["owned_by"]).ToNot(BeEmpty())
	})
})
