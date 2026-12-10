package hosttelemetry

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newHub() (*Hub, *clock) {
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	return NewWithClock(c.now), c
}

func f(v float64) *float64 { return &v }

func near(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 0.01 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestTokensPerSecondWindow(t *testing.T) {
	h, c := newHub()
	// 100 tokens in 2 s, finished now: 50 tokens per second.
	h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 100, GenDuration: 2 * time.Second})
	near(t, "tps", h.Telemetry("n").TokensPerSecond, 50)

	// Two requests at once add up.
	h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 100, GenDuration: 2 * time.Second})
	near(t, "tps concurrent", h.Telemetry("n").TokensPerSecond, 100)

	// After the window no request generated: no reading, not zero.
	c.add(13 * time.Second)
	if tel := h.Telemetry("n"); tel != nil && tel.TokensPerSecond != nil {
		t.Fatalf("expected no rate after the window, got %v", *tel.TokensPerSecond)
	}
}

func TestTokensPerSecondClipsToWindow(t *testing.T) {
	h, c := newHub()
	// 20 s of generation, 200 tokens, ended 5 s ago: 5 s of it (50 tokens)
	// is inside a window that ends now... the window is 10 s so the part
	// from -10 to -5 counts: 5 s, 50 tokens.
	h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 200, GenDuration: 20 * time.Second})
	c.add(5 * time.Second)
	near(t, "clipped", h.Telemetry("n").TokensPerSecond, 10)
}

func TestSamplesWithoutTimingAreSkipped(t *testing.T) {
	h, c := newHub()
	h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 100})
	if h.Telemetry("n") != nil {
		t.Fatal("a sample with no duration must not make a reading")
	}
}

func TestPromptRateAndTTFT(t *testing.T) {
	h, c := newHub()
	for i, ms := range []int{100, 200, 300, 400, 1000} {
		_ = i
		h.Record("n", "m", Sample{At: c.now(), TTFT: time.Duration(ms) * time.Millisecond, PromptTokens: 500, PromptDuration: time.Second})
	}
	tel := h.Telemetry("n")
	near(t, "ttft p50", tel.TTFTP50Ms, 300)
	near(t, "ttft p95", tel.TTFTP95Ms, 1000)
	near(t, "prompt tps", tel.PromptTokensPerSecond, 500)

	// TTFT stays for five minutes, the prompt rate for ten seconds.
	c.add(time.Minute)
	tel = h.Telemetry("n")
	if tel.PromptTokensPerSecond != nil {
		t.Fatal("prompt rate must expire after the throughput window")
	}
	near(t, "ttft after 1m", tel.TTFTP50Ms, 300)
	c.add(5 * time.Minute)
	if h.Telemetry("n") != nil {
		t.Fatal("everything expired, expected nil")
	}
}

func TestGPUReadingAndExpiry(t *testing.T) {
	h, c := newHub()
	h.SetGPU("n", GPU{})
	if h.Telemetry("n") != nil {
		t.Fatal("an empty GPU reading must create nothing")
	}
	h.SetGPU("n", GPU{PowerWatts: f(120), TemperatureC: f(55)})
	tel := h.Telemetry("n")
	near(t, "power", tel.PowerWatts, 120)
	near(t, "temp", tel.GPUTemperatureC, 55)
	if tel.GPUUtilizationPercent != nil || tel.TokensPerSecond != nil {
		t.Fatal("unreported fields must stay nil")
	}
	if !tel.SampledAt.Equal(c.now()) {
		t.Fatalf("sampled_at = %v", tel.SampledAt)
	}
	c.add(3 * time.Minute)
	if h.Telemetry("n") != nil {
		t.Fatal("a stale GPU reading must not be shown")
	}
}

func TestPerModelRate(t *testing.T) {
	h, c := newHub()
	h.Record("n", "a", Sample{At: c.now(), CompletionTokens: 40, GenDuration: time.Second})
	h.Record("n", "b", Sample{At: c.now(), CompletionTokens: 10, GenDuration: time.Second})
	near(t, "a", h.ModelTokensPerSecond("n", "a"), 40)
	near(t, "b", h.ModelTokensPerSecond("n", "b"), 10)
	if h.ModelTokensPerSecond("n", "c") != nil || h.ModelTokensPerSecond("x", "a") != nil {
		t.Fatal("unknown model or node must give nil")
	}
	c.add(time.Minute)
	if h.ModelTokensPerSecond("n", "a") != nil {
		t.Fatal("idle model must give nil")
	}
}

func TestTickRingBounds(t *testing.T) {
	h, c := newHub()
	h.SetGPU("n", GPU{PowerWatts: f(100)})
	// Ticks inside one interval add one point.
	h.Tick("n", f(10))
	c.add(10 * time.Second)
	h.Tick("n", f(11))
	c.add(10 * time.Second)
	h.Tick("n", f(12))
	if got := h.History("n", time.Hour); len(got.Points) != 1 {
		t.Fatalf("points = %d, want 1", len(got.Points))
	}
	// Jitter: a tick 28 s after the last still counts.
	c.add(8 * time.Second)
	h.Tick("n", f(13))
	if got := h.History("n", time.Hour); len(got.Points) != 2 {
		t.Fatalf("points = %d, want 2", len(got.Points))
	}
	// Overfill: the ring never grows past one hour of points.
	for range 300 {
		c.add(HistoryInterval)
		h.SetGPU("n", GPU{PowerWatts: f(100)})
		h.Tick("n", nil)
	}
	got := h.History("n", 24*time.Hour)
	if len(got.Points) > 120 || len(got.Points) < 119 {
		t.Fatalf("points = %d, want about 120", len(got.Points))
	}
	if got.IntervalSeconds != 30 {
		t.Fatalf("interval = %d", got.IntervalSeconds)
	}
	for i := 1; i < len(got.Points); i++ {
		if !got.Points[i].TS.After(got.Points[i-1].TS) {
			t.Fatal("points must be oldest first")
		}
	}
	near(t, "power", got.Points[len(got.Points)-1].PowerWatts, 100)
	if got.Points[len(got.Points)-1].VRAMUsedPercent != nil {
		t.Fatal("unknown vram must stay nil")
	}
	// A short window returns fewer points.
	if short := h.History("n", 5*time.Minute); len(short.Points) < 9 || len(short.Points) > 11 {
		t.Fatalf("5 min window gave %d points", len(short.Points))
	}
}

func TestHistoryEmptyAndForget(t *testing.T) {
	h, _ := newHub()
	got := h.History("none", time.Hour)
	if got.Points == nil || len(got.Points) != 0 {
		t.Fatalf("empty history must be a non-nil empty list: %#v", got.Points)
	}
	h.Tick("n", nil)
	if len(h.History("n", time.Hour).Points) != 1 {
		t.Fatal("expected a point")
	}
	h.Forget("n")
	if len(h.History("n", time.Hour).Points) != 0 || h.Telemetry("n") != nil {
		t.Fatal("forget must drop everything")
	}
}

func TestClampWindow(t *testing.T) {
	if d, ok := ClampWindow(48 * time.Hour); !ok || d != time.Hour {
		t.Fatalf("got %v %v", d, ok)
	}
	if d, ok := ClampWindow(5 * time.Minute); !ok || d != 5*time.Minute {
		t.Fatalf("got %v %v", d, ok)
	}
	if _, ok := ClampWindow(0); ok {
		t.Fatal("zero window is not valid")
	}
	if _, ok := ClampWindow(-time.Second); ok {
		t.Fatal("negative window is not valid")
	}
}

func TestSummarize(t *testing.T) {
	h, c := newHub()
	h.Record("a", "m", Sample{At: c.now(), CompletionTokens: 10, GenDuration: time.Second})
	h.SetGPU("a", GPU{PowerWatts: f(100)})
	h.SetGPU("b", GPU{PowerWatts: f(50)})
	s := h.Summarize([]string{"a", "b", "c"})
	near(t, "tps", s.TotalTokensPerSecond, 10)
	near(t, "watts", s.TotalPowerWatts, 150)
	if s.PowerReportingNodes != 2 || s.Nodes != 3 {
		t.Fatalf("%+v", s)
	}
	empty := h.Summarize([]string{"c"})
	if empty.TotalTokensPerSecond != nil || empty.TotalPowerWatts != nil || empty.PowerReportingNodes != 0 || empty.Nodes != 1 {
		t.Fatalf("%+v", empty)
	}
}

func TestConcurrentAccess(t *testing.T) {
	h := New()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := string(rune('a' + i%3))
			for range 500 {
				h.Record(id, "m", Sample{CompletionTokens: 5, GenDuration: time.Millisecond, TTFT: time.Millisecond})
				h.SetGPU(id, GPU{PowerWatts: f(1)})
				h.Tick(id, f(1))
				h.Telemetry(id)
				h.History(id, time.Hour)
				h.Summarize([]string{"a", "b", "c"})
				h.ModelTokensPerSecond(id, "m")
				if i == 0 {
					h.Forget(id)
				}
			}
		}()
	}
	wg.Wait()
}

func TestSamplesAreBounded(t *testing.T) {
	h, c := newHub()
	for range maxSamples + 500 {
		h.Record("n", "m", Sample{At: c.now(), CompletionTokens: 1, GenDuration: time.Millisecond})
	}
	if n := len(h.entries["n"].all.samples); n != maxSamples {
		t.Fatalf("samples = %d, want %d", n, maxSamples)
	}
}

func TestObserverStreamed(t *testing.T) {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	o := NewObserver(start)
	o.Reply(&pb.Reply{}, true, start.Add(50*time.Millisecond)) // empty keep-alive
	o.Reply(&pb.Reply{Message: []byte("hi")}, true, start.Add(300*time.Millisecond))
	o.Reply(&pb.Reply{Message: []byte("!"), Tokens: 11, PromptTokens: 600, CachedTokens: 100,
		TimingTokenGeneration: 500, TimingPromptProcessing: 250}, true, start.Add(900*time.Millisecond))
	s, ok := o.Finish(start.Add(time.Second))
	if !ok {
		t.Fatal("expected a sample")
	}
	if s.TTFT != 300*time.Millisecond {
		t.Fatalf("ttft = %v", s.TTFT)
	}
	if s.CompletionTokens != 11 || s.GenDuration != 500*time.Millisecond {
		t.Fatalf("%+v", s)
	}
	if s.PromptTokens != 500 || s.PromptDuration != 250*time.Millisecond {
		t.Fatalf("prompt %+v", s)
	}
}

func TestObserverStreamedWithoutTimings(t *testing.T) {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	o := NewObserver(start)
	o.Reply(&pb.Reply{Message: []byte("a")}, true, start.Add(100*time.Millisecond))
	o.Reply(&pb.Reply{Message: []byte("b"), Tokens: 21}, true, start.Add(2100*time.Millisecond))
	s, ok := o.Finish(start.Add(2100 * time.Millisecond))
	if !ok || s.CompletionTokens != 20 || s.GenDuration != 2*time.Second || s.TTFT != 100*time.Millisecond {
		t.Fatalf("%+v %v", s, ok)
	}
}

func TestObserverNonStreamed(t *testing.T) {
	start := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	o := NewObserver(start)
	o.Reply(&pb.Reply{Message: []byte("x"), Tokens: 8, PromptTokens: 40, TimingTokenGeneration: 400, TimingPromptProcessing: 80}, false, start.Add(time.Second))
	s, ok := o.Finish(start.Add(time.Second))
	if !ok || s.TTFT != 80*time.Millisecond || s.CompletionTokens != 8 || s.PromptTokens != 40 {
		t.Fatalf("%+v %v", s, ok)
	}
}

func TestObserverNothingToMeasure(t *testing.T) {
	start := time.Now()
	o := NewObserver(start)
	o.Reply(nil, false, start)
	o.Reply(&pb.Reply{Message: []byte("x")}, false, start)
	if _, ok := o.Finish(start.Add(time.Second)); ok {
		t.Fatal("a reply with no timing must give no sample")
	}
}

func TestRunSamplerFeedsTheHubAndStops(t *testing.T) {
	h := New()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.RunSampler(ctx, "local", 5*time.Millisecond, Sources{
			GPU:             func() GPU { return GPU{PowerWatts: f(77)} },
			VRAMUsedPercent: func() *float64 { return f(40) },
		})
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for h.Telemetry("local") == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the sampler did not stop")
	}
	near(t, "power", h.Telemetry("local").PowerWatts, 77)
	pts := h.History("local", time.Hour).Points
	if len(pts) != 1 {
		t.Fatalf("points = %d, want 1 (the interval is 30 s)", len(pts))
	}
	near(t, "vram", pts[0].VRAMUsedPercent, 40)
}

func TestRunSamplerWithoutSources(t *testing.T) {
	h := New()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	h.RunSampler(ctx, "local", 5*time.Millisecond, Sources{})
	if h.Telemetry("local") != nil {
		t.Fatal("no source must mean no reading")
	}
}
