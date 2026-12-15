// SPDX-License-Identifier: MIT
package localai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

type stagedSource struct{}

func (stagedSource) StagedModels(_ context.Context, nodeID string, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
	return &workerctl.StagedModelsAnswer{Models: map[string]workerctl.StagedModelStatus{
		q.Models[0].Model: {Pinned: true, Restageable: q.Models[0].Files},
	}}, nil
}

var _ = Describe("The staged models of a backend node", func() {
	var (
		registry *nodes.NodeRegistry
		id       string
	)

	BeforeEach(func() {
		db, err := sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "nodes.db")+"?_busy_timeout=5000", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		node := &nodes.BackendNode{Name: "w1", NodeType: nodes.NodeTypeBackend, Address: "127.0.0.1:50051"}
		Expect(registry.Register(context.Background(), node, true)).To(Succeed())
		id = node.ID
	})

	post := func(handler echo.HandlerFunc, nodeID, body string) *httptest.ResponseRecorder {
		GinkgoHelper()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.SetParamNames("id")
		c.SetParamValues(nodeID)
		Expect(handler(c)).To(Succeed())
		return rec
	}

	query := `{"models":[{"model":"m","files":["w.bin"]}]}`

	It("answers a registered node", func() {
		rec := post(NodeStagedModelsEndpoint(registry, WithStagedModels(stagedSource{})), id, query)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"restageable":["w.bin"]`))
	})

	It("refuses an unknown node, and says when it cannot answer", func() {
		Expect(post(NodeStagedModelsEndpoint(registry, WithStagedModels(stagedSource{})), "nobody", query).Code).To(Equal(http.StatusNotFound))
		Expect(post(NodeStagedModelsEndpoint(registry), id, query).Code).To(Equal(http.StatusConflict))
	})

	It("records the reclaimable disk of a heartbeat", func() {
		beat := HeartbeatEndpoint(registry)
		Expect(post(beat, id, `{"available_disk":5,"total_disk":100,"reclaimable_disk":40}`).Code).To(Equal(http.StatusOK))
		node, err := registry.Get(context.Background(), id)
		Expect(err).ToNot(HaveOccurred())
		Expect(node.ReclaimableDisk).To(BeNumerically("==", 40))
	})
})
