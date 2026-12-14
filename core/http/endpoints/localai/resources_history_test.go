package localai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
)

var _ = Describe("ResourcesHistoryEndpoint", func() {
	get := func(query string) *httptest.ResponseRecorder {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(httptest.NewRequest(http.MethodGet, "/api/resources/history"+query, nil), rec)
		bare := func() *hosthistory.Service { return hosthistory.NewService(hosttelemetry.Local(), nil, nil) }
		Expect(ResourcesHistoryEndpoint(bare)(c)).To(Succeed())
		return rec
	}

	BeforeEach(func() {
		hosttelemetry.Local().Forget(hosttelemetry.LocalID)
		DeferCleanup(func() { hosttelemetry.Local().Forget(hosttelemetry.LocalID) })
	})

	It("is empty before any point", func() {
		rec := get("")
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

	It("has the shape of the node history", func() {
		watts := 95.0
		// A point exists once its interval has ended.
		before := time.Now().Add(-hosttelemetry.HistoryInterval)
		hosttelemetry.Local().SetGPUAt(hosttelemetry.LocalID, hosttelemetry.GPU{PowerWatts: &watts}, before)
		hosttelemetry.Local().TickAt(hosttelemetry.LocalID, nil, before)

		for _, q := range []string{"", "?window=10m", "?window=100h"} {
			rec := get(q)
			Expect(rec.Code).To(Equal(http.StatusOK), q)
			var out hosttelemetry.History
			Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			Expect(out.IntervalSeconds).To(Equal(30))
			Expect(out.Points).To(HaveLen(1), q)
			Expect(*out.Points[0].PowerWatts).To(Equal(95.0))
			// Observed and idle.
			Expect(out.Points[0].TokensPerSecond).To(HaveValue(BeZero()))
		}
	})

	It("refuses a window that is not valid", func() {
		Expect(get("?window=abc").Code).To(Equal(http.StatusBadRequest))
		Expect(get("?window=0").Code).To(Equal(http.StatusBadRequest))
	})
})
