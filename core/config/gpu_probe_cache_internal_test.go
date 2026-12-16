package config

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/pkg/vrambudget"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("gpuProbeCache", func() {
	It("probes once per TTL", func() {
		var calls atomic.Int32
		c := &gpuProbeCache{ttl: time.Hour, probe: func() (string, uint64) {
			calls.Add(1)
			return "nvidia", 16 << 30
		}}
		for range 100 {
			vendor, vram := c.get()
			Expect(vendor).To(Equal("nvidia"))
			Expect(vram).To(Equal(uint64(16 << 30)))
		}
		Expect(calls.Load()).To(Equal(int32(1)))

		c.mu.Lock()
		c.at = time.Now().Add(-2 * time.Hour)
		c.mu.Unlock()
		c.get()
		Eventually(calls.Load).Should(Equal(int32(2)))
	})

	It("refreshes an expired result without blocking callers", func() {
		release := make(chan struct{})
		var calls atomic.Int32
		c := &gpuProbeCache{ttl: time.Hour, probe: func() (string, uint64) {
			if calls.Add(1) > 1 {
				<-release
				return "amd", 8 << 30
			}
			return "nvidia", 16 << 30
		}}
		c.get()

		c.mu.Lock()
		c.at = time.Now().Add(-2 * time.Hour)
		c.mu.Unlock()

		// The refresh is blocked on release: every call returns the old
		// result at once, and only one refresh starts.
		for range 10 {
			vendor, vram := c.get()
			Expect(vendor).To(Equal("nvidia"))
			Expect(vram).To(Equal(uint64(16 << 30)))
		}
		Eventually(calls.Load).Should(Equal(int32(2)))
		c.get()
		Consistently(calls.Load, 50*time.Millisecond).Should(Equal(int32(2)))

		close(release)
		Eventually(func() string { v, _ := c.get(); return v }).Should(Equal("amd"))
		Expect(calls.Load()).To(Equal(int32(2)))
	})

	It("applies the current VRAM budget to the cached figure", func() {
		orig := xsysinfo.DefaultVRAMBudget()
		DeferCleanup(func() { xsysinfo.SetDefaultVRAMBudget(orig) })

		xsysinfo.SetDefaultVRAMBudget(vrambudget.Budget{})
		Expect(budgetedVRAM(16 << 30)).To(Equal(uint64(16 << 30)))
		Expect(budgetedVRAM(0)).To(BeZero())

		b, err := vrambudget.Parse("8GiB")
		Expect(err).ToNot(HaveOccurred())
		xsysinfo.SetDefaultVRAMBudget(b)
		want, _ := b.Apply(16<<30, 16<<30)
		Expect(budgetedVRAM(16 << 30)).To(Equal(want))
		Expect(want).To(Equal(uint64(8 << 30)))
	})
})

// BenchmarkLocalGPU measures the GPU lookup SetDefaults does for every
// request: a probe each time, as before the cache, and the cached lookup.
func BenchmarkLocalGPU(b *testing.B) {
	b.Run("probe", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, v := probeLocalGPU()
			_ = budgetedVRAM(v)
		}
	})
	b.Run("cached", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = localGPU()
		}
	})
}
