package xsysinfo

import (
	"testing"
	"time"
)

func ptr(v float64) *float64 { return &v }

func eq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestParseNvidiaSMITelemetry(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want GPUTelemetry
	}{
		{"empty", "", GPUTelemetry{}},
		{"one gpu", "37, 215.40, 61\n", GPUTelemetry{ptr(37), ptr(215.40), ptr(61)}},
		{"two gpus sum power and take max", "10, 100.5, 50\n90, 200.25, 70\n", GPUTelemetry{ptr(90), ptr(300.75), ptr(70)}},
		{"power not available", "12, [N/A], 44\n", GPUTelemetry{ptr(12), nil, ptr(44)}},
		{"not supported everywhere", "[Not Supported], [Not Supported], [Not Supported]\n", GPUTelemetry{}},
		{"one gpu without power", "5, [N/A], 40\n6, 80, 41\n", GPUTelemetry{ptr(6), ptr(80), ptr(41)}},
		{"zero is a reading", "0, 0.00, 30\n", GPUTelemetry{ptr(0), ptr(0), ptr(30)}},
		{"wrong field count is skipped", "1, 2\n3, 4, 5, 6\n", GPUTelemetry{}},
		{"garbage and NaN", "abc, NaN, x\n", GPUTelemetry{}},
		{"out of range utilisation is dropped", "250, 10, 20\n", GPUTelemetry{nil, ptr(10), ptr(20)}},
		{"negative power is dropped", "10, -5, 20\n", GPUTelemetry{ptr(10), nil, ptr(20)}},
		{"blank lines and spaces", "\n  7 ,  8.5 , 9  \n\n", GPUTelemetry{ptr(7), ptr(8.5), ptr(9)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseNvidiaSMITelemetry(tc.in)
			if !eq(got.UtilizationPercent, tc.want.UtilizationPercent) ||
				!eq(got.PowerWatts, tc.want.PowerWatts) ||
				!eq(got.TemperatureC, tc.want.TemperatureC) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			if tc.want.Empty() != got.Empty() {
				t.Fatalf("Empty mismatch")
			}
		})
	}
}

func TestGPUTelemetryCacheHoldsOneInterval(t *testing.T) {
	now := time.Unix(1000, 0)
	calls := 0
	c := &gpuTelemetryCache{
		maxAge:  10 * time.Second,
		now:     func() time.Time { return now },
		collect: func() GPUTelemetry { calls++; return GPUTelemetry{PowerWatts: ptr(float64(calls))} },
	}
	c.get()
	now = now.Add(9 * time.Second)
	c.get()
	if calls != 1 {
		t.Fatalf("collected %d times inside the interval, want 1", calls)
	}
	now = now.Add(2 * time.Second)
	if got := c.get(); calls != 2 || *got.PowerWatts != 2 {
		t.Fatalf("expected a refresh after the interval, calls=%d", calls)
	}
}
