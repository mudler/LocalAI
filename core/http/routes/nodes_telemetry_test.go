// SPDX-License-Identifier: MIT
package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/natsauth"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("Node telemetry routes", func() {
	var (
		registry *nodes.NodeRegistry
		node     *nodes.BackendNode
		denyAll  = func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error { return c.NoContent(http.StatusForbidden) }
		}
		allow = func(next echo.HandlerFunc) echo.HandlerFunc { return next }
	)

	build := func(adminMw echo.MiddlewareFunc) *echo.Echo {
		e := echo.New()
		routes.RegisterNodeAdminRoutes(e, registry, nil, nil, nil, &config.ApplicationConfig{}, adminMw, nil, "", "", natsauth.Config{}, nil, nil)
		return e
	}
	get := func(e *echo.Echo, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	BeforeEach(func() {
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		node = &nodes.BackendNode{Name: "w1", NodeType: nodes.NodeTypeBackend, Address: "w1:1"}
		Expect(registry.Register(context.Background(), node, true)).To(Succeed())
	})

	It("keeps the history and summary behind the admin middleware", func() {
		e := build(denyAll)
		Expect(get(e, "/api/nodes/"+node.ID+"/history").Code).To(Equal(http.StatusForbidden))
		Expect(get(e, "/api/nodes/summary").Code).To(Equal(http.StatusForbidden))
		Expect(get(e, "/api/nodes/history").Code).To(Equal(http.StatusForbidden))
	})

	It("answers an empty history for a node without points", func() {
		rec := get(build(allow), "/api/nodes/"+node.ID+"/history")
		Expect(rec.Code).To(Equal(http.StatusOK))
		var out hosttelemetry.History
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out.Live).To(HaveLen(60))
		Expect(out.Live[59].WindowSeconds).To(Equal(10))
		out.Live = nil
		legacy, err := json.Marshal(out)
		Expect(err).NotTo(HaveOccurred())
		Expect(legacy).To(MatchJSON(`{"interval_seconds":30,"points":[],"window_seconds":3600,"stored":false,"summary":{"observed_seconds":0,"requests":0}}`))
	})

	It("answers 404 for an unknown node", func() {
		Expect(get(build(allow), "/api/nodes/ghost/history").Code).To(Equal(http.StatusNotFound))
	})

	It("answers 400 for a window that is not valid", func() {
		e := build(allow)
		Expect(get(e, "/api/nodes/"+node.ID+"/history?window=soon").Code).To(Equal(http.StatusBadRequest))
		Expect(get(e, "/api/nodes/"+node.ID+"/history?window=-5m").Code).To(Equal(http.StatusBadRequest))
		Expect(get(e, "/api/nodes/"+node.ID+"/history?window=0s").Code).To(Equal(http.StatusBadRequest))
	})

	It("returns the points of the window and clamps a long window to one hour", func() {
		hub := registry.Telemetry()
		power := 120.0
		// A point exists once its interval has ended.
		before := time.Now().Add(-hosttelemetry.HistoryInterval)
		hub.SetGPUAt(node.ID, hosttelemetry.GPU{PowerWatts: &power}, before)
		hub.TickAt(node.ID, nil, before)
		e := build(allow)

		for _, q := range []string{"", "?window=1h", "?window=15m", "?window=72h"} {
			rec := get(e, "/api/nodes/"+node.ID+"/history"+q)
			Expect(rec.Code).To(Equal(http.StatusOK), q)
			var out hosttelemetry.History
			Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			Expect(out.IntervalSeconds).To(Equal(30))
			Expect(out.Points).To(HaveLen(1), q)
			Expect(*out.Points[0].PowerWatts).To(Equal(120.0))
			Expect(out.Points[0].TS).To(BeTemporally("~", time.Now(), time.Minute))
		}
		// The raw JSON shows unknown values as null, not as missing, and an
		// observed idle interval as a rate of zero.
		rec := get(e, "/api/nodes/"+node.ID+"/history")
		Expect(rec.Body.String()).To(ContainSubstring(`"tokens_per_second":0`))
		Expect(rec.Body.String()).To(ContainSubstring(`"vram_used_percent":null`))
	})

	It("serves the downsampled history of every node in one answer", func() {
		ram := 40.0
		before := time.Now().Add(-hosttelemetry.HistoryInterval)
		registry.Telemetry().TickAt(node.ID, nil, before)
		registry.Telemetry().SetRAMAt(node.ID, &ram, before)
		other := &nodes.BackendNode{Name: "w2", NodeType: nodes.NodeTypeBackend, Address: "w2:1"}
		Expect(registry.Register(context.Background(), other, true)).To(Succeed())

		rec := get(build(allow), "/api/nodes/history?window=1h&step=5m")
		Expect(rec.Code).To(Equal(http.StatusOK))
		var out hosttelemetry.Batch
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out.IntervalSeconds).To(Equal(300))
		Expect(out.Nodes).To(HaveLen(1))
		Expect(rec.Body.String()).NotTo(ContainSubstring(`"live"`))
		Expect(*out.Nodes[node.ID].Points[0].RAMUsedPercent).To(Equal(40.0))
		Expect(out.Total.Points).To(HaveLen(1))
	})

	It("answers 400 for a batch window or step that is not valid", func() {
		e := build(allow)
		Expect(get(e, "/api/nodes/history?window=soon").Code).To(Equal(http.StatusBadRequest))
		Expect(get(e, "/api/nodes/history?step=-1s").Code).To(Equal(http.StatusBadRequest))
	})

	It("keeps the daily history behind the admin middleware", func() {
		e := build(denyAll)
		Expect(get(e, "/api/nodes/history/daily").Code).To(Equal(http.StatusForbidden))
		Expect(get(e, "/api/nodes/"+node.ID+"/history/daily").Code).To(Equal(http.StatusForbidden))
	})

	It("says when no history is stored", func() {
		rec := get(build(allow), "/api/nodes/"+node.ID+"/history/daily")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"stored":false,"days":[]`))
	})

	It("serves the stored history of a node and of the cluster", func() {
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "history.db"), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err := hosthistory.NewStore(context.Background(), db)
		Expect(err).ToNot(HaveOccurred())
		hub := registry.Telemetry()
		registry.SetHistory(hosthistory.NewService(hub, store, nil))
		hub.Record(node.ID, "m", hosttelemetry.Sample{CompletionTokens: 42, GenDuration: time.Millisecond})
		hosthistory.NewRecorder(hosthistory.RecorderOptions{Hub: hub, Store: store}).Close()
		e := build(allow)

		var daily hosthistory.Daily
		rec := get(e, "/api/nodes/"+node.ID+"/history/daily?days=7")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(rec.Body.Bytes(), &daily)).To(Succeed())
		Expect(daily.Days).To(HaveLen(7))
		Expect(daily.Last7.Summary.Tokens).To(Equal(new(42.0)))

		var cluster hosthistory.Cluster
		rec = get(e, "/api/nodes/history/daily?days=30")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(rec.Body.Bytes(), &cluster)).To(Succeed())
		Expect(cluster.Days).To(HaveLen(30))
		Expect(cluster.Workers).To(HaveLen(1))
		Expect(cluster.Workers[0].Name).To(Equal("w1"))
		Expect(cluster.Workers[0].Summary.Tokens).To(Equal(new(42.0)))

		var history hosttelemetry.History
		rec = get(e, "/api/nodes/"+node.ID+"/history?window=24h")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(rec.Body.Bytes(), &history)).To(Succeed())
		Expect(history.Stored).To(BeTrue())
		Expect(history.IntervalSeconds).To(Equal(900))
		Expect(history.Summary.Tokens).To(Equal(new(42.0)))

		raw, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		Expect(raw.Close()).To(Succeed())
		// A database that is gone costs the stored history only.
		Expect(get(e, "/api/nodes/"+node.ID+"/history?window=24h").Code).To(Equal(http.StatusInternalServerError))
		Expect(get(e, "/api/nodes/"+node.ID+"/history").Code).To(Equal(http.StatusOK))
	})

	It("answers 400 for a number of days that is not valid", func() {
		e := build(allow)
		Expect(get(e, "/api/nodes/history/daily?days=week").Code).To(Equal(http.StatusBadRequest))
		Expect(get(e, "/api/nodes/"+node.ID+"/history/daily?days=0").Code).To(Equal(http.StatusBadRequest))
	})

	It("serves the cluster summary", func() {
		rec := get(build(allow), "/api/nodes/summary")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(MatchJSON(`{"power_reporting_nodes":0,"nodes":1}`))
	})
})
