package localai_test

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/http/middleware"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

var _ = Describe("LocalAIMetricsEndpoint compression", func() {
	// Other specs of this suite start several LocalAI instances in one process,
	// and their exporters collide on the global registry, which then answers 500.
	BeforeEach(func() {
		registerer, gatherer := prometheus.DefaultRegisterer, prometheus.DefaultGatherer
		DeferCleanup(func() {
			prometheus.DefaultRegisterer, prometheus.DefaultGatherer = registerer, gatherer
		})
		registry := prometheus.NewRegistry()
		registry.MustRegister(collectors.NewGoCollector())
		prometheus.DefaultRegisterer, prometheus.DefaultGatherer = registry, registry
	})

	scrape := func(acceptEncoding string, middlewares ...echo.MiddlewareFunc) *httptest.ResponseRecorder {
		e := echo.New()
		e.Use(middlewares...)
		e.GET("/metrics", localai.LocalAIMetricsEndpoint())

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Accept-Encoding", acceptEncoding)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))
		return rec
	}

	expectPrometheusText := func(body []byte) {
		GinkgoHelper()
		Expect(len(body)).To(BeNumerically(">", middleware.DefaultCompressionMinLength))
		Expect(string(body)).To(HavePrefix("# HELP "))
		Expect(string(body)).To(ContainSubstring("promhttp_metric_handler_requests_total"))
	}

	It("gzips the body once when the compression middleware is on", func() {
		rec := scrape("gzip", middleware.Compression(middleware.DefaultCompressionMinLength))

		Expect(rec.Header().Values("Content-Encoding")).To(Equal([]string{"gzip"}))
		zr, err := gzip.NewReader(rec.Body)
		Expect(err).ToNot(HaveOccurred())
		decoded, err := io.ReadAll(zr)
		Expect(err).ToNot(HaveOccurred())
		expectPrometheusText(decoded)
	})

	It("serves plain text to a client that asks for identity", func() {
		rec := scrape("identity", middleware.Compression(middleware.DefaultCompressionMinLength))

		Expect(rec.Header().Values("Content-Encoding")).To(BeEmpty())
		expectPrometheusText(rec.Body.Bytes())
	})

	It("serves plain text when the compression middleware is off", func() {
		rec := scrape("gzip")

		Expect(rec.Header().Values("Content-Encoding")).To(BeEmpty())
		expectPrometheusText(rec.Body.Bytes())
	})
})
