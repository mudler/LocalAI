package xsysinfo

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Apple GPU memory", func() {
	const gib = uint64(1 << 30)
	// recommendedMaxWorkingSetSize of a 16 GiB Apple M4.
	const m4Limit = uint64(12713115648)

	metal := func(v uint64) func() uint64 { return func() uint64 { return v } }

	DescribeTable("the wired memory limit",
		func(ram, wiredMB, fromMetal, want uint64) {
			Expect(appleWiredLimit(ram, wiredMB, metal(fromMetal))).To(Equal(want))
		},
		Entry("is what Metal reports", 16*gib, uint64(0), m4Limit, m4Limit),
		Entry("is the limit the user raised", 16*gib, uint64(14336), m4Limit, 14*gib),
		Entry("is the limit the user lowered", 16*gib, uint64(8192), m4Limit, 8*gib),
		Entry("never exceeds the RAM (sysctl)", 16*gib, uint64(1<<20), m4Limit, 16*gib),
		Entry("never exceeds the RAM (Metal)", 16*gib, uint64(0), 32*gib, 16*gib),
		Entry("is two thirds of the RAM when Metal does not answer", 24*gib, uint64(0), uint64(0), 16*gib),
		Entry("is unknown when the RAM is unknown", uint64(0), uint64(8192), m4Limit, uint64(0)),
	)

	It("does not ask Metal when the user set a limit", func() {
		asked := false
		appleWiredLimit(16*gib, 8192, func() uint64 { asked = true; return m4Limit })
		Expect(asked).To(BeFalse())
	})

	DescribeTable("the usage inside the limit",
		func(available, wantFree uint64) {
			g := appleGPUInfo("Apple M4", &SystemRAMInfo{Total: 16 * gib, Available: available}, 12*gib)
			Expect(g.Vendor).To(Equal(VendorApple))
			Expect(g.TotalVRAM).To(Equal(12 * gib))
			Expect(g.FreeVRAM).To(Equal(wantFree))
			Expect(g.UsedVRAM).To(Equal(12*gib - wantFree))
			Expect(g.UsagePercent).To(BeNumerically("~", float64(12*gib-wantFree)/float64(12*gib)*100, 0.001))
		},
		Entry("has the whole limit free on an idle host", 14*gib, 12*gib),
		Entry("has no more free than the host has available", 3*gib, 3*gib),
		Entry("is full when nothing is available", uint64(0), uint64(0)),
	)

	It("reports no usage without a limit", func() {
		g := appleGPUInfo("Apple M4", &SystemRAMInfo{}, 0)
		Expect(g.TotalVRAM).To(BeZero())
		Expect(g.UsagePercent).To(BeZero())
	})

	It("sizes the host memory of a Mac by the GPU limit, not the RAM", func() {
		host := HostMemoryOf([]GPUMemoryInfo{{Name: "Apple M4", Vendor: VendorApple, TotalVRAM: m4Limit}})
		Expect(host.Kind).To(Equal(MemoryKindUnified))
		Expect(host.Total).To(Equal(m4Limit))
	})
})
