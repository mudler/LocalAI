package localai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/reclaim"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type storageSource struct {
	mu sync.Mutex
	s  reclaim.Settings
}

func (*storageSource) Interval() time.Duration { return time.Minute }
func (f *storageSource) Settings(reclaim.Category) reclaim.Settings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.s
}

type storageCollector struct {
	mu      sync.Mutex
	items   []reclaim.Item
	deleted []string
}

func (*storageCollector) Category() reclaim.Category { return reclaim.CategoryModels }
func (*storageCollector) DiskPath() string           { return "/x" }
func (c *storageCollector) Items(context.Context) ([]reclaim.Item, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]reclaim.Item(nil), c.items...), nil
}

func (c *storageCollector) Delete(_ context.Context, it reclaim.Item) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleted = append(c.deleted, it.ID)
	for i, x := range c.items {
		if x.ID == it.ID {
			c.items = append(c.items[:i], c.items[i+1:]...)
			break
		}
	}
	return nil
}

var _ = Describe("The storage reclaim API", func() {
	var (
		e   *echo.Echo
		src *storageSource
		col *storageCollector
		now = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	)

	do := func(method, path string, body any) (int, map[string]any) {
		var rd *bytes.Reader
		if body != nil {
			b, err := json.Marshal(body)
			Expect(err).NotTo(HaveOccurred())
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		out := map[string]any{}
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed(), rec.Body.String())
		return rec.Code, out
	}

	BeforeEach(func() {
		src = &storageSource{s: reclaim.Settings{Enabled: true, MaxSize: "100", MinFree: "0"}}
		col = &storageCollector{items: []reclaim.Item{
			{ID: "old", Size: 60, LastUsed: now.Add(-30 * time.Hour)},
			{ID: "mid", Size: 40, LastUsed: now.Add(-20 * time.Hour)},
			{ID: "new", Size: 50, LastUsed: now.Add(-10 * time.Hour)},
		}}
		enf := reclaim.NewEnforcer(src,
			reclaim.WithClock(func() time.Time { return now }),
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 900, 1000, nil }))
		enf.Register(col)
		e = echo.New()
		e.GET("/api/storage", StorageStatusEndpoint(enf))
		e.POST("/api/storage/reclaim", StorageReclaimEndpoint(enf))
	})

	It("lists every category with its state", func() {
		code, body := do(http.MethodGet, "/api/storage", nil)
		Expect(code).To(Equal(http.StatusOK))
		cats := body["categories"].([]any)
		Expect(cats).To(HaveLen(3))
		models := cats[0].(map[string]any)
		Expect(models["category"]).To(Equal("models"))
		Expect(models["available"]).To(BeTrue())
		Expect(models["enabled"]).To(BeTrue())
		Expect(models["used_bytes"]).To(BeEquivalentTo(150))
		Expect(models["item_count"]).To(BeEquivalentTo(3))
		Expect(models["disk_free_bytes"]).To(BeEquivalentTo(900))
		Expect(models["disk_total_bytes"]).To(BeEquivalentTo(1000))
		Expect(models["limits"].(map[string]any)["max_size_bytes"]).To(BeEquivalentTo(100))
		Expect(cats[1].(map[string]any)["available"]).To(BeFalse())
		Expect(body["recent_events"]).To(BeEmpty())
	})

	It("returns the plan of a dry run and deletes nothing", func() {
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": true})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["dry_run"]).To(BeTrue())
		Expect(body["sufficient"]).To(BeTrue())
		Expect(body["bytes_freed"]).To(BeEquivalentTo(60))
		evict := body["evict"].([]any)
		Expect(evict).To(HaveLen(1))
		first := evict[0].(map[string]any)
		Expect(first["id"]).To(Equal("old"))
		Expect(first["size_bytes"]).To(BeEquivalentTo(60))
		Expect(first["reason"]).To(Equal("size_cap"))
		Expect(first["last_used"]).ToNot(BeEmpty())
		Expect(col.deleted).To(BeEmpty())
	})

	It("is a dry run when dry_run is left out", func() {
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models"})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["dry_run"]).To(BeTrue())
		Expect(col.deleted).To(BeEmpty())
	})

	It("lists protected items apart from the plan", func() {
		col.items[0].Protected = true
		_, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": true})
		Expect(body["protected"].([]any)[0].(map[string]any)["id"]).To(Equal("old"))
		Expect(body["evict"].([]any)[0].(map[string]any)["id"]).To(Equal("mid"))
	})

	It("deletes when dry_run is false and records the events", func() {
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": false})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["dry_run"]).To(BeFalse())
		Expect(body["bytes_freed"]).To(BeEquivalentTo(60))
		Expect(body["deleted"].([]any)).To(HaveLen(1))
		Expect(col.deleted).To(Equal([]string{"old"}))

		_, status := do(http.MethodGet, "/api/storage", nil)
		events := status["recent_events"].([]any)
		Expect(events).To(HaveLen(1))
		Expect(events[0].(map[string]any)["id"]).To(Equal("old"))
		Expect(events[0].(map[string]any)["category"]).To(Equal("models"))
	})

	It("answers 507 with the storage_limit error when the limit cannot be met", func() {
		for i := range col.items {
			col.items[i].Protected = true
		}
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": false})
		Expect(code).To(Equal(http.StatusInsufficientStorage))
		errObj := body["error"].(map[string]any)
		Expect(errObj["type"]).To(Equal("storage_limit"))
		Expect(errObj["category"]).To(Equal("models"))
		Expect(errObj["limit"]).To(BeEquivalentTo(100))
		Expect(errObj["limit_kind"]).To(Equal("max_size"))
		Expect(errObj["shortfall_bytes"]).To(BeEquivalentTo(50))
		Expect(errObj["message"]).ToNot(BeEmpty())
		Expect(col.deleted).To(BeEmpty())
	})

	It("reports an insufficient plan on a dry run without an error status", func() {
		for i := range col.items {
			col.items[i].Protected = true
		}
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": true})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["sufficient"]).To(BeFalse())
		Expect(body["shortfall_bytes"]).To(BeEquivalentTo(50))
	})

	It("plans a dry run for incoming bytes and lists every item when asked", func() {
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{
			"category": "models", "incoming_bytes": 40, "include_items": true,
		})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["incoming_bytes"]).To(BeEquivalentTo(40))
		Expect(body["evict"].([]any)).To(HaveLen(2))
		items := body["items"].([]any)
		Expect(items).To(HaveLen(3))
		first := items[0].(map[string]any)
		Expect(first["id"]).To(Equal("old"))
		Expect(first["position"]).To(BeEquivalentTo(1))
		Expect(first["due_reason"]).To(Equal("size_cap"))
		Expect(col.deleted).To(BeEmpty())
	})

	It("names the limit when a download can never fit", func() {
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "incoming_bytes": 500})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["sufficient"]).To(BeFalse())
		Expect(body["limit_kind"]).To(Equal("max_size"))
		Expect(body["limit_bytes"]).To(BeEquivalentTo(100))
		Expect(col.deleted).To(BeEmpty())
	})

	It("refuses the dry run parameters where they make no sense, and deletes nothing", func() {
		for _, req := range []map[string]any{
			{"category": "models", "dry_run": false, "incoming_bytes": 1},
			{"category": "models", "dry_run": false, "include_items": true},
			{"category": "outputs", "include_items": true},
			{"category": "models", "incoming_bytes": -1},
			{"category": "models", "incoming_bytes": int64(reclaim.MaxIncoming) + 1},
		} {
			code, _ := do(http.MethodPost, "/api/storage/reclaim", req)
			Expect(code).To(Equal(http.StatusBadRequest), "%v", req)
		}
		Expect(col.deleted).To(BeEmpty())
	})

	It("refuses to delete from a category that is not enabled", func() {
		src.mu.Lock()
		src.s.Enabled = false
		src.mu.Unlock()
		code, body := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": false})
		Expect(code).To(Equal(http.StatusConflict))
		Expect(body["error"].(map[string]any)["type"]).To(Equal("storage_reclaim_disabled"))
		Expect(col.deleted).To(BeEmpty())

		code, body = do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "models", "dry_run": true})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["enabled"]).To(BeFalse())
	})

	It("rejects an unknown category and a category with no collector", func() {
		code, _ := do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "cache"})
		Expect(code).To(Equal(http.StatusBadRequest))
		code, _ = do(http.MethodPost, "/api/storage/reclaim", map[string]any{"category": "outputs"})
		Expect(code).To(Equal(http.StatusNotFound))
	})
})
