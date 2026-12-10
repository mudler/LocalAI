package xsysinfo

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// GPUTelemetry is one reading of the live state of the GPUs of this host.
// Every field is a pointer: a field that the platform does not report stays
// nil. A nil field means "no reading", never zero.
type GPUTelemetry struct {
	// UtilizationPercent is the highest GPU utilisation of all GPUs, 0 to 100.
	UtilizationPercent *float64
	// PowerWatts is the power draw summed over all GPUs that report it.
	PowerWatts *float64
	// TemperatureC is the highest GPU temperature of all GPUs.
	TemperatureC *float64
}

// Empty reports whether the reading has no value at all.
func (t GPUTelemetry) Empty() bool {
	return t.UtilizationPercent == nil && t.PowerWatts == nil && t.TemperatureC == nil
}

// nvidiaTelemetryArgs is the nvidia-smi query that ParseNvidiaSMITelemetry reads.
var nvidiaTelemetryArgs = []string{
	"--query-gpu=utilization.gpu,power.draw,temperature.gpu",
	"--format=csv,noheader,nounits",
}

// ParseNvidiaSMITelemetry reads the output of
//
//	nvidia-smi --query-gpu=utilization.gpu,power.draw,temperature.gpu --format=csv,noheader,nounits
//
// There is one line per GPU. A field that holds "[N/A]", "[Not Supported]" or
// any other text that is not a number is skipped for that GPU, so it never
// becomes a zero. Power is the sum over the GPUs that report it. Temperature
// and utilisation are the highest value, because one hot or busy GPU is what
// an operator needs to see.
func ParseNvidiaSMITelemetry(out string) GPUTelemetry {
	var t GPUTelemetry
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) != 3 {
			continue
		}
		if v, ok := parseSMINumber(fields[0]); ok && v >= 0 && v <= 100 {
			t.UtilizationPercent = maxOf(t.UtilizationPercent, v)
		}
		if v, ok := parseSMINumber(fields[1]); ok && v >= 0 {
			sum := v
			if t.PowerWatts != nil {
				sum += *t.PowerWatts
			}
			t.PowerWatts = &sum
		}
		if v, ok := parseSMINumber(fields[2]); ok {
			t.TemperatureC = maxOf(t.TemperatureC, v)
		}
	}
	return t
}

func parseSMINumber(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v != v { // NaN is not a reading
		return 0, false
	}
	return v, true
}

func maxOf(cur *float64, v float64) *float64 {
	if cur != nil && *cur >= v {
		return cur
	}
	return &v
}

// gpuTelemetryTimeout bounds one nvidia-smi call. A hung driver must not stall
// the heartbeat of the worker.
const gpuTelemetryTimeout = 3 * time.Second

// gpuTelemetryCache keeps the last reading for one interval, so that several
// callers in one heartbeat period start nvidia-smi only once.
type gpuTelemetryCache struct {
	mu      sync.Mutex
	at      time.Time
	value   GPUTelemetry
	maxAge  time.Duration
	now     func() time.Time
	collect func() GPUTelemetry
}

func (c *gpuTelemetryCache) get() GPUTelemetry {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if !c.at.IsZero() && now.Sub(c.at) < c.maxAge {
		return c.value
	}
	c.value = c.collect()
	c.at = now
	return c.value
}

var nvidiaTelemetry = &gpuTelemetryCache{
	maxAge:  10 * time.Second,
	now:     time.Now,
	collect: readNvidiaTelemetry,
}

// ReadGPUTelemetry returns the utilisation, power draw and temperature of the
// GPUs of this host, cached for ten seconds.
//
// Only NVIDIA is read, through nvidia-smi. A host without nvidia-smi, such as
// Apple silicon or a Jetson board that has no nvidia-smi, gets an empty
// reading: those platforms are not reported yet, and the caller must show no
// value rather than a guess. A GPU that reports "[N/A]" for a field leaves the
// field unset too.
func ReadGPUTelemetry() GPUTelemetry {
	return nvidiaTelemetry.get()
}

func readNvidiaTelemetry() GPUTelemetry {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return GPUTelemetry{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), gpuTelemetryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, nvidiaTelemetryArgs...).Output()
	if err != nil {
		xlog.Debug("nvidia-smi telemetry query failed", "error", err)
		return GPUTelemetry{}
	}
	return ParseNvidiaSMITelemetry(string(out))
}

// AddTo puts the readings that exist into a heartbeat body, under the names
// the frontend reads. A reading that is nil adds no key, so an older frontend
// and a platform without readings both see the heartbeat they always saw.
func (t GPUTelemetry) AddTo(body map[string]any) {
	if t.UtilizationPercent != nil {
		body["gpu_utilization_percent"] = *t.UtilizationPercent
	}
	if t.PowerWatts != nil {
		body["power_watts"] = *t.PowerWatts
	}
	if t.TemperatureC != nil {
		body["gpu_temperature_c"] = *t.TemperatureC
	}
}
