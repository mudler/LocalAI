// SPDX-License-Identifier: MIT
package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/natsauth"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type anyStagedModels struct{}

func (anyStagedModels) StagedModels(context.Context, string, workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
	return &workerctl.StagedModelsAnswer{}, nil
}

var _ = Describe("The staged models route of a node", func() {
	const regToken = "shared-registration-token"
	var (
		registry    *nodes.NodeRegistry
		autoApprove bool
		e           *echo.Echo
	)

	call := func(path, body, bearer string) *httptest.ResponseRecorder {
		GinkgoHelper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	join := func(name string) (string, string) {
		GinkgoHelper()
		rec := call("/api/node/register", `{"name":"`+name+`","address":"10.0.0.1:50051","token":"`+regToken+`"}`, "")
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		node, err := registry.GetByName(GinkgoT().Context(), name)
		Expect(err).ToNot(HaveOccurred())
		return node.ID, extractNodeToken(rec.Body.String())
	}

	setup := func() {
		var err error
		registry, err = nodes.NewNodeRegistry(testutil.SetupTestDB())
		Expect(err).ToNot(HaveOccurred())
		e = echo.New()
		RegisterNodeSelfServiceRoutes(e, registry, regToken, autoApprove, nil, "", natsauth.Config{}, localai.WithStagedModels(anyStagedModels{}))
	}

	It("takes the credential of that node only", func() {
		autoApprove = true
		setup()
		id, cred := join("w1")
		_, other := join("w2")
		path := "/api/node/" + id + "/staged-models"
		Expect(call(path, `{}`, "").Code).To(Equal(http.StatusUnauthorized))
		Expect(call(path, `{}`, regToken).Code).To(Equal(http.StatusUnauthorized))
		Expect(call(path, `{}`, other).Code).To(Equal(http.StatusUnauthorized))
		Expect(call(path, `{}`, cred).Code).To(Equal(http.StatusOK))
	})

	It("answers nothing to a node that no admin approved", func() {
		autoApprove = false
		setup()
		id, cred := join("w1")
		Expect(call("/api/node/"+id+"/staged-models", `{}`, cred).Code).To(Equal(http.StatusForbidden))
	})

	It("refuses an oversized query", func() {
		autoApprove = true
		setup()
		id, cred := join("w1")
		body := `{"probe":["` + strings.Repeat("a", 5<<20) + `"]}`
		Expect(call("/api/node/"+id+"/staged-models", body, cred).Code).To(Equal(http.StatusBadRequest))
	})
})

var _ = Describe("The storage routes of a node, for admins", func() {
	It("are behind the admin middleware", func() {
		registry, err := nodes.NewNodeRegistry(testutil.SetupTestDB())
		Expect(err).ToNot(HaveOccurred())
		node := &nodes.BackendNode{Name: "w1", Address: "10.0.0.1:50051", ReclaimProtocol: 1}
		Expect(registry.Register(GinkgoT().Context(), node, true)).To(Succeed())

		serve := func(admin bool, method, path, body string) *httptest.ResponseRecorder {
			e := echo.New()
			adminMw := func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					if !admin {
						return c.NoContent(http.StatusForbidden)
					}
					return next(c)
				}
			}
			RegisterNodeAdminRoutes(e, registry, nil, nil, nil, nil, adminMw, nil, "", "", natsauth.Config{}, nil, nil,
				localai.WithNodeStorage(&nodes.WorkerStorage{Registry: registry}))
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			return rec
		}

		base := "/api/nodes/" + node.ID + "/reclaim"
		for _, r := range [][3]string{
			{http.MethodGet, base, ""},
			{http.MethodPut, base + "/settings", `{"models":{"enabled":false}}`},
			{http.MethodDelete, base + "/settings", ""},
			{http.MethodPost, base + "/run", `{"category":"models"}`},
		} {
			Expect(serve(false, r[0], r[1], r[2]).Code).To(Equal(http.StatusForbidden), r[0]+" "+r[1])
			rec := serve(true, r[0], r[1], r[2])
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			Expect(rec.Body.String()).To(ContainSubstring(`"supported":true`))
			Expect(rec.Body.String()).To(ContainSubstring(`"reachable":false`))
		}
		Expect(serve(true, http.MethodPost, base+"/run", `{"category":"outputs"}`).Code).To(Equal(http.StatusBadRequest))
		Expect(serve(true, http.MethodGet, "/api/nodes/nope/reclaim", "").Code).To(Equal(http.StatusNotFound))
	})
})
