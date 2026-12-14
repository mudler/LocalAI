package localai

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/testutil"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Node weight HTTP handlers", func() {
	var registry *nodes.NodeRegistry

	BeforeEach(func() {
		db := testutil.SetupTestDB()
		var err error
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
	})

	call := func(h echo.HandlerFunc, method, id, body string) *httptest.ResponseRecorder {
		e := echo.New()
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.SetParamNames("id")
		c.SetParamValues(id)
		Expect(h(c)).To(Succeed())
		return rec
	}

	seed := func(ctx SpecContext) string {
		n := &nodes.BackendNode{ID: "weight-node", Name: "weight-node", Address: "10.0.0.7:50051", Status: nodes.StatusHealthy}
		Expect(registry.Register(ctx, n, true)).To(Succeed())
		return n.ID
	}

	It("leaves a node at the default weight until an admin sets one", func(ctx SpecContext) {
		id := seed(ctx)
		node, err := registry.Get(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Weight).To(Equal(nodes.DefaultNodeWeight))
		Expect(node.WeightManuallySet).To(BeFalse())
	})

	It("sets the weight, keeps it across re-registration, and resets it", func(ctx SpecContext) {
		id := seed(ctx)

		rec := call(UpdateNodeWeightEndpoint(registry), http.MethodPut, id, `{"weight":250}`)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"weight":250`))
		node, err := registry.Get(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Weight).To(Equal(250))

		n := &nodes.BackendNode{ID: id, Name: "weight-node", Address: "10.0.0.7:50051", Status: nodes.StatusHealthy, Weight: 10}
		Expect(registry.Register(ctx, n, true)).To(Succeed())
		node, err = registry.Get(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Weight).To(Equal(250))

		rec = call(ResetNodeWeightEndpoint(registry), http.MethodDelete, id, "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		node, err = registry.Get(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Weight).To(Equal(nodes.DefaultNodeWeight))
		Expect(node.WeightManuallySet).To(BeFalse())
	})

	It("answers 400 for an invalid weight and stores nothing", func(ctx SpecContext) {
		id := seed(ctx)
		for _, body := range []string{`{"weight":0}`, `{"weight":-3}`, `{"weight":"abc"}`, `{"weight":1.5}`, `{}`, `not json`} {
			rec := call(UpdateNodeWeightEndpoint(registry), http.MethodPut, id, body)
			Expect(rec.Code).To(Equal(http.StatusBadRequest), body)
		}
		node, err := registry.Get(ctx, id)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.Weight).To(Equal(nodes.DefaultNodeWeight))
		Expect(node.WeightManuallySet).To(BeFalse())
	})

	It("answers 404 for an unknown node", func() {
		Expect(call(UpdateNodeWeightEndpoint(registry), http.MethodPut, "nope", `{"weight":5}`).Code).To(Equal(http.StatusNotFound))
		Expect(call(ResetNodeWeightEndpoint(registry), http.MethodDelete, "nope", "").Code).To(Equal(http.StatusNotFound))
	})
})
