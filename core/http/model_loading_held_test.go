package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/nodes"
)

// A request for a model held by a failed load gets 503 with a Retry-After that
// says when the hold ends, and the real cause. It never gets a bare 500.
var _ = Describe("A model held by a failed load", func() {
	It("answers 503 with Retry-After, the cause and the job", func() {
		stop := time.Now().Add(120 * time.Second)
		job := &nodes.ModelLoadJob{TrackingKey: "held-model", Generation: "gen-1", State: nodes.LoadJobStateFailed,
			LastError: "worker out of disk", StopDeadline: &stop}
		err := fmt.Errorf("routing: %w", nodes.NewLoadHeldError(job))

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), rec)

		Expect(respondModelLoading(err, c)).To(BeTrue(), "a held model must be answered as a loading error")
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(rec.Header().Get("Retry-After")).To(MatchRegexp(`^(1[0-9][0-9]|2[0-9][0-9])$`), "the seconds until the hold ends")
		var body schema.ModelLoadingResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Error).ToNot(BeNil())
		Expect(body.Loading).ToNot(BeNil())
		Expect(body.Loading.LastError).To(Equal("worker out of disk"))
		Expect(body.Loading.JobID).To(Equal("gen-1"))
	})
})

// A request whose wait budget ran out while the model is still loading gets the
// phase of the load and its budget, so a client can tell a slow load from a
// stuck one.
var _ = Describe("A model that is still loading", func() {
	It("answers 503 with the phase, when it started and its budget", func() {
		started := time.Now().Add(-2 * time.Minute)
		job := &nodes.ModelLoadJob{TrackingKey: "big-model", Generation: "gen-2", State: nodes.LoadJobStateLoading,
			NodeName: "worker-1", PhaseStartedAt: &started, PhaseBudgetSeconds: 1700}
		err := fmt.Errorf("routing: %w", &nodes.ModelLoadingError{Status: nodes.LoadingStatus(job), RetryAfter: 30 * time.Second})

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), rec)

		Expect(respondModelLoading(err, c)).To(BeTrue())
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		var body schema.ModelLoadingResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(Succeed())
		Expect(body.Loading).ToNot(BeNil())
		Expect(body.Loading.State).To(Equal(nodes.LoadJobStateLoading))
		Expect(body.Loading.PhaseBudgetSeconds).To(Equal(int64(1700)))
		Expect(body.Loading.PhaseStartedAt).ToNot(BeNil())
		Expect(body.Loading.LoadProgress).To(BeNil(), "a backend that reports no progress has none")
	})

	It("answers 503 with the backend's load progress when it reports one", func() {
		pct := 63.0
		job := &nodes.ModelLoadJob{TrackingKey: "big-model", Generation: "gen-3", State: nodes.LoadJobStateLoading,
			NodeName: "worker-1", LoadProgress: &pct}
		err := &nodes.ModelLoadingError{Status: nodes.LoadingStatus(job), RetryAfter: 30 * time.Second}
		Expect(err.Error()).To(ContainSubstring("63%"))

		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), rec)
		Expect(respondModelLoading(err, c)).To(BeTrue())
		var raw map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &raw)).To(Succeed())
		Expect(raw["loading"]).To(HaveKeyWithValue("load_progress", BeNumerically("==", 63)))
	})
})
