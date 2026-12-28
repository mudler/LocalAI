package nodes_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("The backend processes that workers report", func() {
	var (
		ctx              context.Context
		registry, second *nodes.NodeRegistry
	)

	BeforeEach(func() {
		ctx = context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		})
		// Two frontends of one cluster.
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		second, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
	})

	run := func(id string, status model.RunStatus) model.BackendRun {
		return model.BackendRun{ID: id, Process: "m#0", Model: "m", Status: status, StartedAt: time.Now()}
	}
	dismissed := func(r *nodes.NodeRegistry, nodeID string) map[string]bool {
		GinkgoHelper()
		reports, err := r.BackendRuns(ctx)
		Expect(err).ToNot(HaveOccurred())
		out := map[string]bool{}
		for _, run := range reports[nodeID].Runs {
			out[run.ID] = run.Dismissed
		}
		return out
	}

	It("shows the last report on every frontend", func() {
		Expect(registry.SetBackendRuns(ctx, "n1", []model.BackendRun{run("a", model.RunRunning)})).To(Succeed())
		Expect(second.SetBackendRuns(ctx, "n1", []model.BackendRun{run("b", model.RunRunning), run("a", model.RunCrashed)})).To(Succeed())
		reports, err := registry.BackendRuns(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(reports).To(HaveLen(1))
		Expect(reports["n1"].Runs).To(HaveLen(2))
		Expect(reports["n1"].Runs[1].Status).To(Equal(model.RunCrashed))
		Expect(reports["n1"].ReportedAt).To(BeTemporally("~", time.Now(), 5*time.Second))
	})

	It("keeps a dismissal through later reports, for every frontend", func() {
		runs := []model.BackendRun{run("a", model.RunCrashed), run("b", model.RunCrashed)}
		Expect(registry.SetBackendRuns(ctx, "n1", runs)).To(Succeed())
		Expect(registry.DismissBackendRun(ctx, "n1", "a")).To(Succeed())
		Expect(second.SetBackendRuns(ctx, "n1", runs)).To(Succeed())
		Expect(dismissed(second, "n1")).To(Equal(map[string]bool{"a": true, "b": false}))
	})

	It("dismisses only a crash that the worker reported", func() {
		Expect(registry.DismissBackendRun(ctx, "n1", "a")).To(MatchError(model.ErrRunNotFound))
		Expect(registry.SetBackendRuns(ctx, "n1", []model.BackendRun{run("a", model.RunStopped)})).To(Succeed())
		Expect(registry.DismissBackendRun(ctx, "n1", "a")).To(MatchError(model.ErrRunNotFound))
		Expect(registry.DismissBackendRun(ctx, "n1", "b")).To(MatchError(model.ErrRunNotFound))
	})

	It("does not let a worker choose the size of the row", func() {
		runs := make([]model.BackendRun, nodes.MaxReportedRuns+5)
		for i := range runs {
			runs[i] = run(strings.Repeat("x", 4096), model.RunCrashed)
			runs[i].Dismissed = true
		}
		Expect(registry.SetBackendRuns(ctx, "n1", runs)).To(Succeed())
		reports, err := registry.BackendRuns(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(reports["n1"].Runs).To(HaveLen(nodes.MaxReportedRuns))
		Expect(len(reports["n1"].Runs[0].ID)).To(BeNumerically("<=", 512))
		Expect(reports["n1"].Runs[0].Dismissed).To(BeFalse())
	})

	It("removes the report and the relayed logs with the worker", func() {
		node := &nodes.BackendNode{Name: "w", NodeType: nodes.NodeTypeBackend, Address: "10.0.0.1:50051"}
		Expect(registry.Register(ctx, node, true)).To(Succeed())
		Expect(registry.SetBackendRuns(ctx, node.ID, []model.BackendRun{run("a", model.RunCrashed)})).To(Succeed())
		registry.LastLogs().Append(node.ID, "m", model.BackendLogLine{Text: "x"})
		Expect(registry.Deregister(ctx, node.ID)).To(Succeed())
		reports, err := registry.BackendRuns(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(reports).To(BeEmpty())
		Expect(registry.LastLogs().Models(node.ID)).To(BeEmpty())
	})
})

var _ = Describe("The last known logs of a worker", func() {
	line := func(text string) model.BackendLogLine { return model.BackendLogLine{Text: text, Stream: "stderr"} }

	It("keeps what was relayed, and says when", func() {
		var logs nodes.LastLogs
		_, ok := logs.Get("n1", "m")
		Expect(ok).To(BeFalse())
		logs.Append("n1", "m", line("old"))
		logs.Replace("n1", "m", []model.BackendLogLine{line("a")})
		logs.Append("n1", "m", line("b"))
		log, ok := logs.Get("n1", "m")
		Expect(ok).To(BeTrue())
		Expect(log.Lines).To(Equal([]model.BackendLogLine{line("a"), line("b")}))
		Expect(log.ReadAt).To(BeTemporally("~", time.Now(), 5*time.Second))
		Expect(logs.Models("n1")).To(HaveKey("m"))
		Expect(logs.Models("n2")).To(BeEmpty())
	})

	It("bounds the lines, the bytes and the number of logs", func() {
		var logs nodes.LastLogs
		for range 600 {
			logs.Append("n1", "lines", line("x"))
		}
		log, _ := logs.Get("n1", "lines")
		Expect(log.Lines).To(HaveLen(500))
		for range 20 {
			logs.Append("n1", "bytes", line(strings.Repeat("y", 1<<20)))
		}
		log, _ = logs.Get("n1", "bytes")
		total := 0
		for _, l := range log.Lines {
			total += len(l.Text)
		}
		Expect(total).To(BeNumerically("<=", 512<<10))
		for i := range 60 {
			logs.Append("n2", strings.Repeat("m", i+1), line("x"))
		}
		Expect(len(logs.Models("n1")) + len(logs.Models("n2"))).To(Equal(50))
	})
})

var _ = Describe("Hiding the output of a worker's backend", func() {
	zero := privacy.WithLevel(context.Background(), privacy.ZeroRetention)

	serve := func(h http.Handler) (nodes.WorkerNetDialerFor, *nodes.BackendNode) {
		server := httptest.NewServer(h)
		DeferCleanup(server.Close)
		return nodes.DirectWorkerNetDialer(), &nodes.BackendNode{ID: "n1", HTTPAddress: server.Listener.Addr().String()}
	}

	It("hides it on the worker while a zero-retention request runs", func() {
		logs := model.NewBackendLogStore(10)
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		server, err := nodes.StartFileTransferServerWithListener(lis, GinkgoT().TempDir(), GinkgoT().TempDir(), GinkgoT().TempDir(), "secret", 0, logs)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(server.Close)
		node := &nodes.BackendNode{ID: "n1", HTTPAddress: lis.Addr().String()}

		hider := nodes.NewOutputHider(nodes.DirectWorkerNetDialer(), "secret")
		hider.Hide(context.Background(), node, "org/m#0")()
		Expect(logs.OutputHidden("org/m#0")).To(BeFalse())

		release := hider.Hide(zero, node, "org/m#0")
		other := hider.Hide(zero, node, "org/m#0")
		Expect(logs.OutputHidden("org/m#0")).To(BeTrue())
		Expect(logs.OutputHidden("org/m#1")).To(BeFalse())
		release()
		release()
		Consistently(func() bool { return logs.OutputHidden("org/m#0") }, "2500ms", "250ms").Should(BeTrue())
		other()
		Eventually(func() bool { return logs.OutputHidden("org/m#0") }, "5s", "100ms").Should(BeFalse())

		w := httptest.NewRecorder()
		server.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/backend-logs/m/hide", strings.NewReader(`{"holder":"x","seconds":60}`)))
		Expect(w.Code).To(Equal(http.StatusUnauthorized))
	})

	It("lets the request go on with an older worker", func() {
		calls := 0
		dial, node := serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}))
		nodes.NewOutputHider(dial, "").Hide(zero, node, "m#0")()
		Expect(calls).To(Equal(1))
	})
})
