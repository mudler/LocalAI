package xsysinfo

import (
	"path/filepath"

	"github.com/mudler/LocalAI/pkg/vrambudget"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Accelerator selection", func() {
	const gib = uint64(1) << 30

	BeforeEach(func() {
		GinkgoT().Setenv("LOCALAI_GPU_PREFERENCE", "")
		selectedAccelerators(nil)
		DeferCleanup(SetDefaultVRAMBudget, DefaultVRAMBudget())
	})

	hybrid := func() []GPUMemoryInfo {
		root := filepath.Join(GinkgoT().TempDir(), "class", "drm")
		// Strix Halo with a 512 MiB carve-out and a 120 GiB GTT aperture.
		writeSysfsCard(root, "card0", "0000:c5:00.0", map[string]string{
			"vendor": "0x1002", "product_name": "AMD GPU 0",
			"mem_info_vram_total": "536870912", "mem_info_vram_used": "536870912",
			"mem_info_gtt_total": "128849018880", "mem_info_gtt_used": "34359738368",
		})
		writeSysfsCard(root, "card1", "0000:03:00.0", map[string]string{
			"vendor": "0x1002", "product_name": "Radeon RX 7900 XTX",
			"mem_info_vram_total": "25769803776", "mem_info_vram_used": "1073741824",
		})
		gpus := readAMDSysfsGPUMemory(root)
		Expect(gpus).To(HaveLen(2))
		Expect(gpus[0].SharedMemory).To(BeTrue())
		Expect(gpus[1].SharedMemory).To(BeFalse())
		return gpus
	}

	DescribeTable("uses the same devices for registration, heartbeat and sizing",
		func(mode, resolved string, count int, total, free, smallest uint64, unified bool) {
			GinkgoT().Setenv("LOCALAI_GPU_PREFERENCE", mode)
			gpus := hybrid()
			registered := totalVRAM(gpus, nil)
			heartbeat := aggregateGPUInfo(gpus, 0, DefaultVRAMBudget())
			Expect(registered).To(Equal(total))
			Expect(heartbeat.TotalVRAM).To(Equal(registered))
			Expect(heartbeat.FreeVRAM).To(Equal(free))
			Expect(heartbeat.FreeVRAM).To(BeNumerically("<=", registered))
			Expect(heartbeat.GPUCount).To(Equal(count))
			Expect(minNonZeroVRAM(selectedAccelerators(gpus))).To(Equal(smallest))
			Expect(hasUnifiedMemory(gpus)).To(Equal(unified))
			Expect(HybridGPUPreference()).To(Equal(resolved))
		},
		Entry("auto", "", "integrated", 1, 120*gib+gib/2, 88*gib, 120*gib+gib/2, true),
		Entry("discrete", "discrete", "discrete", 1, 24*gib, 23*gib, 24*gib, false),
		Entry("integrated", "integrated", "integrated", 1, 120*gib+gib/2, 88*gib, 120*gib+gib/2, true),
		Entry("all", "all", "all", 2, 144*gib+gib/2, 111*gib, 24*gib, true),
	)

	It("keeps all devices on single-class hosts even if the preferred class is absent", func() {
		gpus := hybrid()
		GinkgoT().Setenv("LOCALAI_GPU_PREFERENCE", "discrete")
		Expect(selectedAccelerators(gpus[:1])).To(Equal(gpus[:1]))
		Expect(HybridGPUPreference()).To(BeEmpty())
		GinkgoT().Setenv("LOCALAI_GPU_PREFERENCE", "integrated")
		Expect(selectedAccelerators(gpus[1:])).To(Equal(gpus[1:]))
		Expect(HybridGPUPreference()).To(BeEmpty())
	})

	It("defaults to discrete when usage is unknown", func() {
		gpus := hybrid()
		gpus[1].UsageUnknown = true
		gpus[1].FreeVRAM, gpus[1].UsedVRAM = 0, 0
		Expect(selectedAccelerators(gpus)).To(Equal(gpus[1:]))
		Expect(HybridGPUPreference()).To(Equal("discrete"))
	})

	It("keeps the registered choice as loads change, refreshing usage and device order", func() {
		gpus := hybrid()
		registered := totalVRAM(gpus, nil)
		gpus[0].FreeVRAM = gib
		gpus[0].UsedVRAM = gpus[0].TotalVRAM - gib
		gpus[0], gpus[1] = gpus[1], gpus[0]
		heartbeat := aggregateGPUInfo(gpus, 0, DefaultVRAMBudget())
		Expect(heartbeat.TotalVRAM).To(Equal(registered))
		Expect(heartbeat.FreeVRAM).To(Equal(gib))
		Expect(heartbeat.UsedVRAM).To(Equal(registered - gib))
	})

	It("uses the worker budget for selection while reporting raw capacity and free bytes", func() {
		gpus := hybrid()
		Expect(totalVRAM(gpus, nil)).To(Equal(120*gib + gib/2))
		SetWorkerGPUSelectionBudget("12GiB")
		DeferCleanup(SetWorkerGPUSelectionBudget, "")
		Expect(totalVRAM(gpus, nil)).To(Equal(24 * gib))
		heartbeat := aggregateGPUInfo(gpus, 0, DefaultVRAMBudget())
		Expect(HybridGPUPreference()).To(Equal("discrete"))
		Expect(heartbeat.TotalVRAM).To(Equal(24 * gib))
		Expect(heartbeat.FreeVRAM).To(Equal(23 * gib))
		Expect(DefaultVRAMBudget().IsSet()).To(BeFalse())
		SetWorkerGPUSelectionBudget("invalid")
		Expect(totalVRAM(gpus, nil)).To(Equal(120*gib + gib/2))
	})

	It("compares budgeted free bytes and caps the overridden total once", func() {
		gpus := hybrid()
		limit, err := vrambudget.Parse("32GiB")
		Expect(err).NotTo(HaveOccurred())
		SetDefaultVRAMBudget(limit)
		Expect(totalVRAM(gpus, nil)).To(Equal(24 * gib))
		fraction, err := vrambudget.Parse("50%")
		Expect(err).NotTo(HaveOccurred())
		SetDefaultVRAMBudget(fraction)
		agg := aggregateGPUInfo(gpus, 80*gib, fraction)
		Expect(HybridGPUPreference()).To(Equal("integrated"))
		Expect(agg.TotalVRAM).To(Equal(40 * gib))
		Expect(agg.FreeVRAM).To(Equal(40 * gib))
	})

	DescribeTable("recognizes shared memory by name and compares against the best discrete GPU",
		func(free uint64, kind string) {
			gpus := []GPUMemoryInfo{
				{Name: "Radeon 8060S", TotalVRAM: 64 * gib, FreeVRAM: free},
				{Name: "RTX 4090", TotalVRAM: 24 * gib, FreeVRAM: 20 * gib},
				{Name: "RTX 4060", TotalVRAM: 8 * gib, FreeVRAM: 8 * gib},
			}
			got, _ := ClassifyMemory(gpus, false)
			Expect(got).To(Equal(kind))
			Expect(hasUnifiedMemory(gpus)).To(Equal(kind == MemoryKindUnified))
		},
		Entry("just below twice the free memory", 40*gib-1, MemoryKindDiscrete),
		Entry("exactly twice the free memory", 40*gib, MemoryKindUnified),
	)
})
