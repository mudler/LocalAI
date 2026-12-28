package localai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("Backend run endpoints", func() {
	var (
		ctx      context.Context
		e        *echo.Echo
		logs     *model.BackendLogStore
		db       *gorm.DB
		registry *nodes.NodeRegistry
	)

	mount := func(reg BackendRunRegistry) {
		e = echo.New()
		e.GET("/api/backend-runs", ListBackendRunsEndpoint(logs, func(name string) bool { return name != "deleted" }, reg))
		e.POST("/api/backend-runs/dismiss", DismissBackendRunEndpoint(logs, reg))
	}

	BeforeEach(func() {
		ctx = context.Background()
		logs = model.NewBackendLogStore(10)
		var err error
		db, err = sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		mount(registry)
	})

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	list := func() BackendRunsResponse {
		GinkgoHelper()
		rec := do(http.MethodGet, "/api/backend-runs", "")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var resp BackendRunsResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		return resp
	}
	worker := func(name string) *nodes.BackendNode {
		GinkgoHelper()
		node := &nodes.BackendNode{Name: name, NodeType: nodes.NodeTypeBackend, Address: "10.0.0.1:50051"}
		Expect(registry.Register(ctx, node, true)).To(Succeed())
		return node
	}
	run := func(id string, status model.RunStatus) model.BackendRun {
		return model.BackendRun{ID: id, Process: "m#0", Model: "m", Status: status, StartedAt: time.Now().Add(-time.Minute)}
	}

	It("answers with lists on a single server", func() {
		mount(nil)
		var body map[string]any
		Expect(json.Unmarshal(do(http.MethodGet, "/api/backend-runs", "").Body.Bytes(), &body)).To(Succeed())
		Expect(body).To(HaveKeyWithValue("runs", BeEmpty()))
		Expect(body).To(HaveKeyWithValue("workers", BeEmpty()))
		Expect(body["storage"]).To(HaveKeyWithValue("persisted", false))
	})

	It("merges its own processes with those of the workers, the newest first", func() {
		node := worker("w1")
		Expect(registry.SetBackendRuns(ctx, node.ID, []model.BackendRun{run("r1", model.RunRunning)})).To(Succeed())
		logs.StartRun("deleted", "llama-cpp", 1)
		resp := list()
		Expect(resp.Runs).To(HaveLen(2))
		Expect(resp.Runs[0].NodeID).To(BeEmpty())
		Expect(resp.Runs[0].ModelRemoved).To(BeTrue())
		Expect(resp.Runs[1].NodeName).To(Equal("w1"))
		Expect(resp.Runs[1].Status).To(Equal(model.RunRunning))
		Expect(resp.Runs[1].ModelRemoved).To(BeFalse())
	})

	It("does not say that a process runs on a worker that is offline or silent", func() {
		offline, silent, old := worker("offline"), worker("silent"), worker("old")
		Expect(registry.SetBackendRuns(ctx, offline.ID, []model.BackendRun{run("a", model.RunRunning), run("b", model.RunCrashed)})).To(Succeed())
		Expect(registry.MarkOffline(ctx, offline.ID)).To(Succeed())
		Expect(registry.SetBackendRuns(ctx, silent.ID, []model.BackendRun{run("c", model.RunRunning)})).To(Succeed())
		Expect(db.Model(&nodes.NodeBackendRuns{}).Where("node_id = ?", silent.ID).Update("reported_at", time.Now().Add(-time.Hour)).Error).To(Succeed())
		registry.LastLogs().Append(offline.ID, "m", model.BackendLogLine{Text: "x"})

		resp := list()
		status := map[string]model.RunStatus{}
		for _, r := range resp.Runs {
			status[r.ID] = r.Status
		}
		Expect(status).To(Equal(map[string]model.RunStatus{"a": model.RunUnknown, "b": model.RunCrashed, "c": model.RunUnknown}))
		workers := map[string]BackendRunWorker{}
		for _, w := range resp.Workers {
			workers[w.NodeID] = w
		}
		Expect(workers[offline.ID].Current).To(BeFalse())
		Expect(workers[offline.ID].LastLogs).To(HaveKey("m"))
		Expect(workers[silent.ID].Current).To(BeFalse())
		Expect(workers[old.ID].ReportedAt).To(BeNil(), "an older worker reports nothing")
	})

	It("dismisses a crash on a worker and refuses what is not a crash", func() {
		node := worker("w1")
		Expect(registry.SetBackendRuns(ctx, node.ID, []model.BackendRun{run("a", model.RunCrashed), run("b", model.RunStopped)})).To(Succeed())
		dismiss := func(id, nodeID string) int {
			return do(http.MethodPost, "/api/backend-runs/dismiss", `{"id":"`+id+`","node_id":"`+nodeID+`"}`).Code
		}
		Expect(dismiss("a", node.ID)).To(Equal(http.StatusNoContent))
		Expect(dismiss("b", node.ID)).To(Equal(http.StatusNotFound))
		Expect(dismiss("a", "")).To(Equal(http.StatusNotFound))
		Expect(dismiss("", node.ID)).To(Equal(http.StatusBadRequest))
		for _, r := range list().Runs {
			Expect(r.Dismissed).To(Equal(r.ID == "a"))
		}
		mount(nil)
		Expect(dismiss("a", node.ID)).To(Equal(http.StatusNotFound))
	})
})

var _ = Describe("Reading the logs of a worker through the frontend", func() {
	It("relays them, and offers the last known lines when the worker is gone", func() {
		ctx := context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		registry, err := nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())

		var query string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			query = r.URL.RawQuery
			_, _ = w.Write([]byte(`[{"timestamp":"2026-01-01T00:00:00Z","stream":"stderr","text":"hello"}]`))
		}))
		DeferCleanup(upstream.Close)
		node := &nodes.BackendNode{Name: "w", NodeType: nodes.NodeTypeBackend, Address: "10.0.0.1:50051", HTTPAddress: upstream.Listener.Addr().String()}
		Expect(registry.Register(ctx, node, true)).To(Succeed())

		e := echo.New()
		e.GET("/api/nodes/:id/backend-logs/:modelId", NodeBackendLogsLinesEndpoint(registry, "", nodes.DirectWorkerNetDialer()))
		e.GET("/api/nodes/:id/backend-logs/:modelId/last-known", NodeLastBackendLogEndpoint(registry))
		get := func(path string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nodes/"+node.ID+"/backend-logs/m"+path, nil))
			return rec
		}
		Expect(get("/last-known").Code).To(Equal(http.StatusNotFound))
		Expect(get("?run=abc").Body.String()).To(ContainSubstring("hello"))
		Expect(query).To(Equal("run=abc"))
		Expect(get("/last-known").Code).To(Equal(http.StatusNotFound), "the lines of one process are not the log")
		Expect(get("").Body.String()).To(ContainSubstring("hello"))
		upstream.Close()
		Expect(get("").Code).To(Equal(http.StatusBadGateway))

		rec := get("/last-known")
		Expect(rec.Code).To(Equal(http.StatusOK))
		var last nodes.LastLog
		Expect(json.Unmarshal(rec.Body.Bytes(), &last)).To(Succeed())
		Expect(last.Lines).To(HaveLen(1))
		Expect(last.Lines[0].Text).To(Equal("hello"))
	})
})
