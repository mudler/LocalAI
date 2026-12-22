// SPDX-License-Identifier: MIT

package monitoring

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

var _ = It("closes the metrics reader on shutdown", func() {
	reader := sdkmetric.NewManualReader()
	service := LocalAIMetricsService{Provider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))}
	Expect(service.Shutdown()).To(Succeed())
	var data metricdata.ResourceMetrics
	Expect(reader.Collect(context.Background(), &data)).To(MatchError(sdkmetric.ErrReaderShutdown))
})
