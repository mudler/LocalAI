package worker

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/xsysinfo"
)

var _ = Describe("Worker registration body", func() {
	BeforeEach(func() {
		originalTotalAvailableVRAM := totalAvailableVRAM
		originalGetGPUAggregateInfo := getGPUAggregateInfo
		originalGetSystemRAMInfo := getSystemRAMInfo
		originalGetCPUInfo := getCPUInfo
		originalDefaultThreads := defaultThreads
		originalReadGPUTelemetry := readGPUTelemetry
		DeferCleanup(func() {
			defaultThreads = originalDefaultThreads
			readGPUTelemetry = originalReadGPUTelemetry
			totalAvailableVRAM = originalTotalAvailableVRAM
			getGPUAggregateInfo = originalGetGPUAggregateInfo
			getSystemRAMInfo = originalGetSystemRAMInfo
			getCPUInfo = originalGetCPUInfo
		})
	})

	It("reports CPU telemetry on registration and clamps utilization", func() {
		getCPUInfo = func() (*xsysinfo.CPUInfo, error) {
			return &xsysinfo.CPUInfo{LogicalCores: 24, UsagePercent: 120, Load1: 3.5}, nil
		}

		body := (&Config{}).registrationBody()

		Expect(body["cpu_logical_cores"]).To(Equal(uint64(24)))
		Expect(body["cpu_usage_percent"]).To(Equal(float64(100)))
		Expect(body["cpu_load_1"]).To(Equal(3.5))
	})

	It("reports the GPU readings that exist on heartbeats and leaves out the others", func() {
		power, temp := 215.5, 64.0
		readGPUTelemetry = func() xsysinfo.GPUTelemetry {
			return xsysinfo.GPUTelemetry{PowerWatts: &power, TemperatureC: &temp}
		}

		body := (&Config{}).heartbeatBody()

		Expect(body).To(HaveKeyWithValue("power_watts", 215.5))
		Expect(body).To(HaveKeyWithValue("gpu_temperature_c", 64.0))
		Expect(body).ToNot(HaveKey("gpu_utilization_percent"))
	})

	It("sends no GPU key when the platform has no reading", func() {
		readGPUTelemetry = func() xsysinfo.GPUTelemetry { return xsysinfo.GPUTelemetry{} }

		body := (&Config{}).heartbeatBody()

		Expect(body).ToNot(HaveKey("power_watts"))
		Expect(body).ToNot(HaveKey("gpu_temperature_c"))
		Expect(body).ToNot(HaveKey("gpu_utilization_percent"))
	})

	It("reports the thread count the worker uses for a model that sets none", func() {
		defaultThreads = func() int { return 6 }

		Expect((&Config{}).registrationBody()).To(HaveKeyWithValue("default_threads", 6))
	})

	It("reports dynamic CPU telemetry on heartbeats", func() {
		getCPUInfo = func() (*xsysinfo.CPUInfo, error) {
			return &xsysinfo.CPUInfo{LogicalCores: 24, UsagePercent: -4, Load1: 1.25}, nil
		}

		body := (&Config{}).heartbeatBody()

		Expect(body["cpu_usage_percent"]).To(Equal(float64(0)))
		Expect(body["cpu_load_1"]).To(Equal(1.25))
		Expect(body).ToNot(HaveKey("cpu_logical_cores"))
	})

	It("omits all CPU fields when sampling fails", func() {
		getCPUInfo = func() (*xsysinfo.CPUInfo, error) { return nil, errors.New("sampling failed") }

		registration := (&Config{}).registrationBody()
		heartbeat := (&Config{}).heartbeatBody()

		for _, body := range []map[string]any{registration, heartbeat} {
			Expect(body).ToNot(HaveKey("cpu_logical_cores"))
			Expect(body).ToNot(HaveKey("cpu_usage_percent"))
			Expect(body).ToNot(HaveKey("cpu_load_1"))
		}
	})

	It("reports the memory settings its env sets, and nothing else", func() {
		cfg := &Config{MaxActiveBackends: "2", ModelSwap: "false", MemoryReclaimerThreshold: "0.8"}
		body := cfg.registrationBody()
		Expect(body["max_active_backends"]).To(Equal(2))
		Expect(body["model_swap"]).To(Equal(false))
		Expect(body["memory_reclaimer_threshold"]).To(Equal(0.8))

		body = (&Config{}).registrationBody()
		Expect(body).ToNot(HaveKey("max_active_backends"))
		Expect(body).ToNot(HaveKey("model_swap"))
		Expect(body).ToNot(HaveKey("memory_reclaimer_threshold"))
	})

	It("drops a memory setting it cannot read", func() {
		body := (&Config{MaxActiveBackends: "many", ModelSwap: "perhaps", DistributedMemoryEviction: "sometimes"}).registrationBody()
		Expect(body).ToNot(HaveKey("max_active_backends"))
		Expect(body).ToNot(HaveKey("model_swap"))
		Expect(body).ToNot(HaveKey("distributed_memory_eviction"))
	})

	It("reports the node's eviction for memory as allow or never, and inherit as nothing", func() {
		for env, want := range map[string]string{"allow": "allow", "true": "allow", "never": "never", "false": "never", "Never": "never"} {
			Expect((&Config{DistributedMemoryEviction: env}).registrationBody()).To(HaveKeyWithValue("distributed_memory_eviction", want), env)
		}
		Expect((&Config{DistributedMemoryEviction: "inherit"}).registrationBody()).ToNot(HaveKey("distributed_memory_eviction"))
		Expect((&Config{}).registrationBody()).ToNot(HaveKey("distributed_memory_eviction"))
	})

	It("includes the VRAM budget in the registration body when set", func() {
		cfg := &Config{VRAMBudget: "80%"}
		body := cfg.registrationBody()
		Expect(body["vram_budget"]).To(Equal("80%"))
	})

	It("omits an empty VRAM budget", func() {
		cfg := &Config{}
		body := cfg.registrationBody()
		_, present := body["vram_budget"]
		Expect(present).To(BeFalse())
	})

	It("reports raw total_vram regardless of the budget", func() {
		// The worker reports RAW VRAM; the server resolves and enforces the
		// budget. It must never pre-cap total_vram locally, so total_vram equals
		// the raw xsysinfo reading whether or not a budget is set.
		rawTotal, _ := xsysinfo.TotalAvailableVRAM()
		cfg := &Config{VRAMBudget: "50%"}
		body := cfg.registrationBody()
		Expect(body["total_vram"]).To(Equal(rawTotal))
	})

	It("reports the LOCALAI_VRAM_TOTAL figure instead of detection, with the budget as a string", func() {
		// #13531: detection read NUMA node RAM as VRAM. The operator's total
		// replaces it; the budget stays a string the frontend resolves.
		xsysinfo.ApplyVRAMTotalSetting("40GB")
		DeferCleanup(func() { xsysinfo.SetVRAMTotalOverride(0) })

		body := (&Config{VRAMBudget: "50%"}).registrationBody()
		Expect(body["total_vram"]).To(Equal(uint64(40_000_000_000)))
		Expect(body["vram_budget"]).To(Equal("50%"))

		// No tool reports usage on such a host: the heartbeat leaves the
		// frontend's available VRAM alone instead of claiming it is all free.
		if len(xsysinfo.GetGPUMemoryUsage()) == 0 {
			Expect((&Config{}).heartbeatBody()).ToNot(HaveKey("available_vram"))
		}
	})

	It("reports RAM when GPU memory is visible", func() {
		totalAvailableVRAM = func() (uint64, error) {
			return 24_000, nil
		}
		getSystemRAMInfo = func() (*xsysinfo.SystemRAMInfo, error) {
			return &xsysinfo.SystemRAMInfo{Total: 64_000, Available: 48_000}, nil
		}

		body := (&Config{}).registrationBody()

		Expect(body["total_vram"]).To(Equal(uint64(24_000)))
		Expect(body["total_ram"]).To(Equal(uint64(64_000)))
		Expect(body["available_ram"]).To(Equal(uint64(48_000)))
	})

	It("reports current RAM in heartbeats when GPU memory is visible", func() {
		getGPUAggregateInfo = func() xsysinfo.GPUAggregateInfo {
			return xsysinfo.GPUAggregateInfo{TotalVRAM: 24_000, FreeVRAM: 12_000}
		}
		getSystemRAMInfo = func() (*xsysinfo.SystemRAMInfo, error) {
			return &xsysinfo.SystemRAMInfo{Total: 64_000, Available: 40_000}, nil
		}

		body := (&Config{}).heartbeatBody()

		Expect(body["available_vram"]).To(Equal(uint64(12_000)))
		Expect(body["available_ram"]).To(Equal(uint64(40_000)))
	})

	It("omits available VRAM from heartbeats when the GPU usage is unknown", func() {
		// For example a Windows GPU without the memory performance counters:
		// the total is known, the free memory is not. Total as free would
		// overstate the capacity to the scheduler.
		getGPUAggregateInfo = func() xsysinfo.GPUAggregateInfo {
			return xsysinfo.GPUAggregateInfo{TotalVRAM: 24_000, UsageUnknown: true}
		}

		body := (&Config{}).heartbeatBody()

		Expect(body).ToNot(HaveKey("available_vram"))
	})
})
