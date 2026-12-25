package localai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/loadoutcome"
)

var _ = Describe("Load outcome endpoints", func() {
	var (
		e        *echo.Echo
		outcomes *loadoutcome.Service
		workers  func(context.Context) ([]string, error)
	)

	BeforeEach(func() {
		var err error
		outcomes, err = loadoutcome.New(context.Background(), nil)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(outcomes.Close)
		workers = func(context.Context) ([]string, error) { return []string{"n1"}, nil }
		e = echo.New()
		e.GET("/api/load-outcomes", ListLoadOutcomesEndpoint(outcomes, LoadOutcomeScope{
			ModelExists: func(name string) bool { return name != "deleted" },
			WorkerIDs:   func(ctx context.Context) ([]string, error) { return workers(ctx) },
		}))
		e.POST("/api/load-outcomes/dismiss", DismissLoadOutcomeEndpoint(outcomes))
	})

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	list := func() []loadoutcome.Outcome {
		rec := do(http.MethodGet, "/api/load-outcomes", "")
		Expect(rec.Code).To(Equal(http.StatusOK))
		var resp LoadOutcomesResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		return resp.Outcomes
	}
	dismiss := func(o loadoutcome.Outcome) int {
		body, err := json.Marshal(DismissLoadOutcomeRequest{Model: o.Model, NodeID: o.NodeID, EndedAt: o.EndedAt})
		Expect(err).ToNot(HaveOccurred())
		return do(http.MethodPost, "/api/load-outcomes/dismiss", string(body)).Code
	}

	It("returns an empty list, not null, before any load", func() {
		Expect(do(http.MethodGet, "/api/load-outcomes", "").Body.String()).To(MatchJSON(`{"outcomes":[]}`))
	})

	It("lists the outcomes of this server and of the workers", func() {
		outcomes.Record(loadoutcome.Outcome{Model: "a", StartedAt: time.Now()}, nil)
		outcomes.Record(loadoutcome.Outcome{Model: "a", NodeID: "n1", NodeName: "worker-a", StartedAt: time.Now()}, errors.New("out of memory"))
		got := list()
		Expect(got).To(HaveLen(2))
		Expect(got[0].NodeName).To(Equal("worker-a"))
		Expect(got[0].Error).To(Equal("out of memory"))
		Expect(got[1].Status).To(Equal(loadoutcome.StatusLoaded))
	})

	It("leaves out a deleted model and a removed worker", func() {
		outcomes.Record(loadoutcome.Outcome{Model: "deleted"}, errors.New("x"))
		outcomes.Record(loadoutcome.Outcome{Model: "a", NodeID: "gone"}, errors.New("x"))
		Expect(list()).To(BeEmpty())
	})

	It("keeps the workers when the registry cannot be read", func() {
		workers = func(context.Context) ([]string, error) { return nil, errors.New("database is down") }
		outcomes.Record(loadoutcome.Outcome{Model: "a", NodeID: "n1"}, errors.New("x"))
		Expect(list()).To(HaveLen(1))
	})

	It("dismisses the failure that the caller saw", func() {
		outcomes.Record(loadoutcome.Outcome{Model: "a"}, errors.New("x"))
		Expect(dismiss(list()[0])).To(Equal(http.StatusNoContent))
		Expect(list()[0].Dismissed).To(BeTrue())
	})

	It("refuses to dismiss a failure that a newer one replaced", func() {
		outcomes.Record(loadoutcome.Outcome{Model: "a"}, errors.New("first"))
		seen := list()[0]
		time.Sleep(time.Millisecond)
		outcomes.Record(loadoutcome.Outcome{Model: "a"}, errors.New("second"))
		Expect(dismiss(seen)).To(Equal(http.StatusConflict))
		Expect(list()[0].Dismissed).To(BeFalse())
	})

	It("answers 404 for a model with no failed load and 400 for a bad body", func() {
		Expect(dismiss(loadoutcome.Outcome{Model: "a", EndedAt: time.Now()})).To(Equal(http.StatusNotFound))
		Expect(do(http.MethodPost, "/api/load-outcomes/dismiss", `{"model":"a"}`).Code).To(Equal(http.StatusBadRequest))
		Expect(do(http.MethodPost, "/api/load-outcomes/dismiss", `{`).Code).To(Equal(http.StatusBadRequest))
	})
})
