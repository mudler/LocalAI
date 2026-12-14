package application

import (
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"
)

// localTelemetryInterval is how often the GPU of this machine is read. The
// history keeps a point every 30 s, so the readings are never older than that.
const localTelemetryInterval = 10 * time.Second

// startLocalTelemetry samples the machine that runs this process: the GPU
// readings and the history behind GET /api/resources/history.
//
// It runs in single mode. A distributed frontend takes its telemetry from the
// workers, so it samples its own machine only when it has a GPU of its own.
func (a *Application) startLocalTelemetry(options *config.ApplicationConfig) {
	if a.IsDistributed() {
		if vendor, _ := xsysinfo.DetectGPUVendor(); vendor == "" {
			return
		}
	}
	xlog.Debug("Sampling the telemetry of this machine")
	go hosttelemetry.Local().RunSampler(options.Context, hosttelemetry.LocalID, localTelemetryInterval, hosttelemetry.Sources{
		GPU: func() hosttelemetry.GPU {
			r := xsysinfo.ReadGPUTelemetry()
			return hosttelemetry.GPU{UtilizationPercent: r.UtilizationPercent, PowerWatts: r.PowerWatts, TemperatureC: r.TemperatureC}
		},
		VRAMUsedPercent: func() *float64 {
			agg := xsysinfo.GetGPUAggregateInfo()
			if agg.TotalVRAM == 0 || agg.UsageUnknown {
				return nil
			}
			used := agg.UsagePercent
			return &used
		},
		RAMUsedPercent: func() *float64 {
			ram, err := xsysinfo.GetSystemRAMInfo()
			if err != nil || ram.Total == 0 {
				return nil
			}
			used := ram.UsagePercent
			return &used
		},
	})
}
