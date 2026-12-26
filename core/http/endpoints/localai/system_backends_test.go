// SPDX-License-Identifier: MIT
package localai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("SystemInformations backends", func() {
	It("lists a backend once when it is both installed and set as an external gRPC backend", func() {
		cl := config.NewModelConfigLoader(GinkgoT().TempDir())
		ml := model.NewModelLoader(&system.SystemState{})
		ml.SetExternalBackend("llama-cpp", "/backends/llama-cpp/run.sh")
		ml.SetExternalBackend("whisper", "/backends/whisper/run.sh")
		appConfig := &config.ApplicationConfig{
			ExternalGRPCBackends: map[string]string{
				"llama-cpp": "remote-host:50051",
				"custom":    "/opt/custom/run.sh",
			},
		}
		app := echo.New()
		app.GET("/system", localai.SystemInformations(cl, ml, appConfig, nil, nil))
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/system", nil))
		Expect(rec.Code).To(Equal(http.StatusOK))
		var response struct {
			Backends []string `json:"backends"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		Expect(response.Backends).To(ConsistOf("custom", "llama-cpp", "whisper"))
	})
})
