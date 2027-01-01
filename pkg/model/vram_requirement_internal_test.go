package model

import (
	"errors"
	"testing"
	"time"

	"github.com/mudler/LocalAI/pkg/xsysinfo"
)

const giB uint64 = 1 << 30

type vramTestProcessManager struct {
	calls        []string
	reasons      []StopReason
	loading      []string
	failShutdown bool
	onShutdown   func(name string)
}

func (p *vramTestProcessManager) ShutdownModel(name string) error {
	p.calls = append(p.calls, name)
	if p.onShutdown != nil {
		p.onShutdown(name)
	}
	if p.failShutdown {
		return errors.New("shutdown failed")
	}
	return nil
}

func (p *vramTestProcessManager) ShutdownModelForce(name string) error {
	return p.ShutdownModel(name)
}

func (p *vramTestProcessManager) ShutdownModelAtAddressFor(name, _ string, _ bool, reason StopReason) error {
	p.reasons = append(p.reasons, reason)
	return p.ShutdownModel(name)
}

func (p *vramTestProcessManager) LoadingModelIDs() []string {
	return p.loading
}

func vramGPUs(free ...uint64) []xsysinfo.GPUMemoryInfo {
	out := make([]xsysinfo.GPUMemoryInfo, 0, len(free))
	for i, f := range free {
		out = append(out, xsysinfo.GPUMemoryInfo{
			Index: i, TotalVRAM: 16 * giB, FreeVRAM: f, UsedVRAM: (16 * giB) - f,
		})
	}
	return out
}

func newVRAMTestWatchDog(pm ProcessManager, enabled bool) (*WatchDog, *[]time.Duration) {
	sleeps := &[]time.Duration{}
	wd := NewWatchDog(WithProcessManager(pm), WithVRAMRequirementEviction(enabled))
	wd.vramReleaseTimeout = 30 * time.Millisecond
	wd.vramReleasePollInterval = 10 * time.Millisecond
	wd.vramSleep = func(d time.Duration) {
		*sleeps = append(*sleeps, d)
	}
	return wd, sleeps
}

func addModelAt(wd *WatchDog, addr, name string, lastUsed time.Time) {
	wd.AddAddressModelMap(addr, name)
	if !lastUsed.IsZero() {
		wd.lastUsed[addr] = lastUsed
	}
}

func TestEnforceVRAMRequirementIsOffByDefault(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, false)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(1 * giB) }
	addModelAt(wd, "a1", "model1", time.Now())

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 0 || res.NeedMore || len(pm.calls) != 0 {
		t.Fatalf("disabled policy evicted %+v calls=%v", res, pm.calls)
	}
}

func TestEnforceVRAMRequirementZeroReqNoOp(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(1 * giB) }
	addModelAt(wd, "a1", "model1", time.Now())

	if res := wd.EnforceVRAMRequirement(VRAMRequirement{}); res.EvictedCount != 0 || res.NeedMore {
		t.Fatalf("zero requirement should be a no-op, got %+v", res)
	}
}

func TestEnforceVRAMRequirementEvictsOldestUntilFitsWithStopMemory(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		free := []uint64{1 * giB, 3 * giB, 12 * giB}
		i := min(len(pm.calls), len(free)-1)
		return vramGPUs(free[i])
	}
	base := time.Now()
	addModelAt(wd, "a1", "model-oldest", base)
	addModelAt(wd, "a2", "model-middle", base.Add(time.Second))
	addModelAt(wd, "a3", "model-newest", base.Add(2*time.Second))

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 2 || res.NeedMore {
		t.Fatalf("got %+v, want 2 evictions without NeedMore", res)
	}
	if len(pm.calls) != 2 || pm.calls[0] != "model-oldest" || pm.calls[1] != "model-middle" {
		t.Fatalf("evicted %v, want oldest then next-oldest", pm.calls)
	}
	for i, reason := range pm.reasons {
		if reason != StopMemory {
			t.Fatalf("eviction %d stop reason = %q, want %q", i, reason, StopMemory)
		}
	}
	if status, got := classifyExit(pm.reasons[0], false, exitInfo{known: true, code: 1}); status != RunStopped || got != StopMemory {
		t.Fatalf("classifyExit = (%q, %q), want stopped/%q", status, got, StopMemory)
	}
	if _, ok := wd.addressModelMap["a3"]; !ok {
		t.Fatal("newest idle model should remain loaded")
	}
}

func TestEnforceVRAMRequirementMultiGPUTopKVsSumAll(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	// Four GPUs with 6 GiB free each = 24 GiB total, but top-2 is only 12 GiB.
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm.calls) == 0 {
			return vramGPUs(6*giB, 6*giB, 6*giB, 6*giB)
		}
		return vramGPUs(10*giB, 8*giB, 6*giB, 6*giB)
	}
	addModelAt(wd, "a1", "model1", time.Now())

	res := wd.EnforceVRAMRequirement(VRAMRequirement{Total: 16 * giB, GPUs: 2})
	if res.EvictedCount != 1 || res.NeedMore {
		t.Fatalf("top-2 (12 GiB) < 16 GiB should evict even though sum-all is 24 GiB; got %+v", res)
	}
}

func TestEnforceVRAMRequirementTotalOnlyDefaultsToAllEligibleGPUs(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		return vramGPUs(6*giB, 6*giB, 6*giB, 6*giB)
	}
	addModelAt(wd, "a1", "model1", time.Now())

	// GPUs == 0 with Total > 0 means all 4 eligible GPUs (sum 24 GiB >= 20 GiB).
	res := wd.EnforceVRAMRequirement(VRAMRequirement{Total: 20 * giB, GPUs: 0})
	if res.EvictedCount != 0 || res.NeedMore {
		t.Fatalf("total-only on 4 GPUs (24 GiB >= 20 GiB) should fit without eviction; got %+v", res)
	}
}

func TestEnforceVRAMRequirementPerGPUFloorAndTopK(t *testing.T) {
	// 2 GPUs [15, 5]: sum is 20 >= 16, but only 1 GPU clears per_gpu=8.
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm.calls) == 0 {
			return vramGPUs(15*giB, 5*giB)
		}
		return vramGPUs(15*giB, 9*giB)
	}
	addModelAt(wd, "a1", "m1", time.Now())

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 8 * giB, Total: 16 * giB, GPUs: 2})
	if res.EvictedCount != 1 {
		t.Fatalf("expected eviction when only 1 of 2 GPUs clears per_gpu floor; got %+v", res)
	}

	// 4 GPUs [12, 9, 8, 2], per_gpu=8, total=22, gpus=2: 3 pass floor, top-2 is 21 < 22.
	pm2 := &vramTestProcessManager{}
	wd2, _ := newVRAMTestWatchDog(pm2, true)
	wd2.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm2.calls) == 0 {
			return vramGPUs(12*giB, 9*giB, 8*giB, 2*giB)
		}
		return vramGPUs(12*giB, 10*giB, 8*giB, 2*giB)
	}
	addModelAt(wd2, "a1", "m1", time.Now())

	res2 := wd2.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 8 * giB, Total: 22 * giB, GPUs: 2})
	if res2.EvictedCount != 1 {
		t.Fatalf("expected eviction when top-2 passing per_gpu floor is 21 < 22; got %+v", res2)
	}

	// 4 GPUs [12, 10, 4, 2], per_gpu=8, total=20, gpus=2: fits without eviction.
	pm3 := &vramTestProcessManager{}
	wd3, _ := newVRAMTestWatchDog(pm3, true)
	wd3.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		return vramGPUs(12*giB, 10*giB, 4*giB, 2*giB)
	}
	addModelAt(wd3, "a1", "m1", time.Now())

	res3 := wd3.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 8 * giB, Total: 20 * giB, GPUs: 2})
	if res3.EvictedCount != 0 {
		t.Fatalf("expected no eviction when top-2 passing per_gpu floor is 22 >= 20; got %+v", res3)
	}
}

func TestEnforceVRAMRequirementStaticCapacityChecks(t *testing.T) {
	cases := []struct {
		name string
		gpus []xsysinfo.GPUMemoryInfo
		req  VRAMRequirement
	}{
		{
			name: "single GPU too small",
			gpus: []xsysinfo.GPUMemoryInfo{{Index: 0, TotalVRAM: 8 * giB, FreeVRAM: 1 * giB}},
			req:  VRAMRequirement{PerGPU: 12 * giB, GPUs: 1},
		},
		{
			name: "fewer eligible GPUs than requested",
			gpus: vramGPUs(1 * giB),
			req:  VRAMRequirement{PerGPU: 4 * giB, GPUs: 2},
		},
		{
			name: "top-k total capacity too small even though sum-all fits",
			gpus: []xsysinfo.GPUMemoryInfo{
				{Index: 0, TotalVRAM: 12 * giB, FreeVRAM: 1 * giB},
				{Index: 1, TotalVRAM: 12 * giB, FreeVRAM: 1 * giB},
				{Index: 2, TotalVRAM: 12 * giB, FreeVRAM: 1 * giB},
			},
			req: VRAMRequirement{Total: 28 * giB, GPUs: 2},
		},
		{
			name: "fewer than k cards meet per_gpu TotalVRAM",
			gpus: []xsysinfo.GPUMemoryInfo{
				{Index: 0, TotalVRAM: 32 * giB, FreeVRAM: 1 * giB},
				{Index: 1, TotalVRAM: 8 * giB, FreeVRAM: 1 * giB},
			},
			req: VRAMRequirement{PerGPU: 12 * giB, Total: 24 * giB, GPUs: 2},
		},
		{
			name: "all GPUs unknown telemetry",
			gpus: []xsysinfo.GPUMemoryInfo{
				{Index: 0, TotalVRAM: 16 * giB, UsageUnknown: true},
				{Index: 1, TotalVRAM: 16 * giB, UsageUnknown: true},
			},
			req: VRAMRequirement{PerGPU: 8 * giB, GPUs: 1},
		},
		{
			name: "unknown GPU drops eligible count below k",
			gpus: []xsysinfo.GPUMemoryInfo{
				{Index: 0, TotalVRAM: 16 * giB, FreeVRAM: 1 * giB},
				{Index: 1, TotalVRAM: 16 * giB, UsageUnknown: true},
			},
			req: VRAMRequirement{Total: 20 * giB, GPUs: 2},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pm := &vramTestProcessManager{}
			wd, _ := newVRAMTestWatchDog(pm, true)
			wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return tc.gpus }
			addModelAt(wd, "a1", "model1", time.Now())

			res := wd.EnforceVRAMRequirement(tc.req)
			if res.EvictedCount != 0 || res.NeedMore || len(pm.calls) != 0 {
				t.Fatalf("%s: expected no eviction, got %+v calls=%v", tc.name, res, pm.calls)
			}
			if _, ok := wd.addressModelMap["a1"]; !ok {
				t.Fatalf("%s: model should remain tracked", tc.name)
			}
		})
	}
}

func TestEnforceVRAMRequirementUnknownGPUIsNotFree(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	addModelAt(wd, "a1", "model1", time.Now())

	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm.calls) > 0 {
			return []xsysinfo.GPUMemoryInfo{
				{Index: 0, TotalVRAM: 16 * giB, FreeVRAM: 12 * giB},
				{Index: 1, TotalVRAM: 16 * giB, UsageUnknown: true},
			}
		}
		return []xsysinfo.GPUMemoryInfo{
			{Index: 0, TotalVRAM: 16 * giB, FreeVRAM: 1 * giB},
			{Index: 1, TotalVRAM: 16 * giB, UsageUnknown: true},
		}
	}

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 9 * giB, GPUs: 1})
	if res.EvictedCount != 1 || len(pm.calls) != 1 {
		t.Fatalf("unknown GPU should not satisfy requirement: %+v calls=%v", res, pm.calls)
	}
}

func TestEnforceVRAMRequirementHonorsVisibleDevicesEnv(t *testing.T) {
	// GPU 1 has 12 GiB free, GPU 0 only has 1 GiB free. Restricting to GPU 0 triggers eviction.
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm.calls) == 0 {
			return vramGPUs(1*giB, 12*giB)
		}
		return vramGPUs(12*giB, 12*giB)
	}
	addModelAt(wd, "a1", "m1", time.Now())

	res := wd.EnforceVRAMRequirementWithEnv(
		VRAMRequirement{PerGPU: 8 * giB, GPUs: 1},
		map[string]string{"CUDA_VISIBLE_DEVICES": "0"},
	)
	if res.EvictedCount != 1 {
		t.Fatalf("CUDA_VISIBLE_DEVICES=0 should ignore free GPU 1; got %+v", res)
	}

	// HIP_VISIBLE_DEVICES=1 sees free GPU 1 -> no eviction.
	pm2 := &vramTestProcessManager{}
	wd2, _ := newVRAMTestWatchDog(pm2, true)
	wd2.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(1*giB, 12*giB) }
	addModelAt(wd2, "a1", "m1", time.Now())

	res2 := wd2.EnforceVRAMRequirementWithEnv(
		VRAMRequirement{PerGPU: 8 * giB, GPUs: 1},
		map[string]string{"HIP_VISIBLE_DEVICES": "1"},
	)
	if res2.EvictedCount != 0 {
		t.Fatalf("HIP_VISIBLE_DEVICES=1 should fit without eviction; got %+v", res2)
	}

	// CUDA_VISIBLE_DEVICES=-1 hides all GPUs -> no eviction.
	res3 := wd2.EnforceVRAMRequirementWithEnv(
		VRAMRequirement{PerGPU: 15 * giB, GPUs: 1},
		map[string]string{"CUDA_VISIBLE_DEVICES": "-1"},
	)
	if res3.EvictedCount != 0 || res3.NeedMore {
		t.Fatalf("CUDA_VISIBLE_DEVICES=-1 should be a no-op; got %+v", res3)
	}

	// UUID selector falls back to all detected GPUs (GPU 1 fits -> no eviction).
	res4 := wd2.EnforceVRAMRequirementWithEnv(
		VRAMRequirement{PerGPU: 8 * giB, GPUs: 1},
		map[string]string{"CUDA_VISIBLE_DEVICES": "GPU-12345678-abcd"},
	)
	if res4.EvictedCount != 0 {
		t.Fatalf("UUID selector should fall back to all GPUs; got %+v", res4)
	}
}

func TestEnforceVRAMRequirementSkipsBusyPinnedZeroLastUsedAndLoading(t *testing.T) {
	pm := &vramTestProcessManager{loading: []string{"model-loading"}}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm.calls) == 0 {
			return vramGPUs(1 * giB)
		}
		return vramGPUs(12 * giB)
	}
	base := time.Now()
	addModelAt(wd, "zero", "model-zero", time.Time{})
	addModelAt(wd, "loading", "model-loading", base)
	addModelAt(wd, "busy", "model-busy", base.Add(time.Second))
	addModelAt(wd, "pinned", "model-pinned", base.Add(2*time.Second))
	addModelAt(wd, "idle", "model-idle", base.Add(3*time.Second))
	wd.Mark("busy")
	wd.SetPinnedModels([]string{"model-pinned"})

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 1 || res.NeedMore {
		t.Fatalf("got %+v, want one idle eviction", res)
	}
	if len(pm.calls) != 1 || pm.calls[0] != "model-idle" {
		t.Fatalf("evicted %v, want only model-idle", pm.calls)
	}
}

func TestEnforceVRAMRequirementBusyReturnsNeedMoreAndZeroLastUsedDoesNot(t *testing.T) {
	// Only busy candidate remains -> NeedMore=true.
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(1 * giB) }
	addModelAt(wd, "busy", "model-busy", time.Now())
	wd.Mark("busy")

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 0 || !res.NeedMore {
		t.Fatalf("only busy model remaining: got %+v, want EvictedCount=0 NeedMore=true", res)
	}

	// Only zero-lastUsed candidate remains -> skipped, NeedMore=false.
	pm2 := &vramTestProcessManager{}
	wd2, _ := newVRAMTestWatchDog(pm2, true)
	wd2.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(1 * giB) }
	addModelAt(wd2, "zero", "model-zero", time.Time{})

	res2 := wd2.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res2.EvictedCount != 0 || res2.NeedMore || len(pm2.calls) != 0 {
		t.Fatalf("zero lastUsed model should be skipped without NeedMore: got %+v calls=%v", res2, pm2.calls)
	}
}

func TestEnforceVRAMRequirementShutdownFailureReturnsNeedMoreAndRetracks(t *testing.T) {
	pm := &vramTestProcessManager{failShutdown: true}
	wd, _ := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(1 * giB) }
	addModelAt(wd, "a1", "model1", time.Now())

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 0 || !res.NeedMore {
		t.Fatalf("shutdown failure: got %+v, want EvictedCount=0 NeedMore=true", res)
	}
	if _, ok := wd.addressModelMap["a1"]; !ok {
		t.Fatal("model should be re-tracked after shutdown failure")
	}
}

func TestEnforceVRAMRequirementPollsDelayedFreeWithoutOverEvicting(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, sleeps := newVRAMTestWatchDog(pm, true)
	reads := 0
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		reads++
		// Initial read: 1 GiB. After eviction 1: first two polls still show 1 GiB,
		// third poll shows 12 GiB (async driver release).
		if len(pm.calls) == 1 && reads >= 4 {
			return vramGPUs(12 * giB)
		}
		return vramGPUs(1 * giB)
	}
	base := time.Now()
	addModelAt(wd, "a1", "oldest", base)
	addModelAt(wd, "a2", "newer", base.Add(time.Second))

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 1 || res.NeedMore {
		t.Fatalf("delayed release should avoid evicting second model; got %+v calls=%v", res, pm.calls)
	}
	if len(*sleeps) != 2 {
		t.Fatalf("expected 2 poll sleeps before delayed free appeared, got %v", *sleeps)
	}
	if _, ok := wd.addressModelMap["a2"]; !ok {
		t.Fatal("newer model should not have been evicted")
	}
}

func TestEnforceVRAMRequirementPollTimeoutProceedsToNextCandidate(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, sleeps := newVRAMTestWatchDog(pm, true)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		if len(pm.calls) >= 2 {
			return vramGPUs(12 * giB)
		}
		return vramGPUs(1 * giB)
	}
	base := time.Now()
	addModelAt(wd, "a1", "oldest", base)
	addModelAt(wd, "a2", "newer", base.Add(time.Second))

	res := wd.EnforceVRAMRequirement(VRAMRequirement{PerGPU: 11 * giB, GPUs: 1})
	if res.EvictedCount != 2 || res.NeedMore {
		t.Fatalf("expected 2 evictions after first release timed out; got %+v", res)
	}
	// 30ms timeout / 10ms interval = 3 sleeps after the first eviction.
	if len(*sleeps) != 3 {
		t.Fatalf("expected bounded 3 poll sleeps after first eviction, got %v", *sleeps)
	}
}

func TestNeedsVRAMRoomForModelSwapOff(t *testing.T) {
	pm := &vramTestProcessManager{}
	wd, _ := newVRAMTestWatchDog(pm, true)
	req := VRAMRequirement{PerGPU: 10 * giB, GPUs: 1}

	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(4 * giB) }
	if !wd.NeedsVRAMRoom(req, nil) {
		t.Fatal("expected NeedsVRAMRoom=true when feasible and insufficient free VRAM")
	}

	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(12 * giB) }
	if wd.NeedsVRAMRoom(req, nil) {
		t.Fatal("expected NeedsVRAMRoom=false when requirement already fits")
	}

	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		return []xsysinfo.GPUMemoryInfo{{Index: 0, TotalVRAM: 8 * giB, FreeVRAM: 4 * giB}}
	}
	if wd.NeedsVRAMRoom(req, nil) {
		t.Fatal("expected NeedsVRAMRoom=false when requirement is statically impossible")
	}

	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo {
		return []xsysinfo.GPUMemoryInfo{{Index: 0, TotalVRAM: 16 * giB, UsageUnknown: true}}
	}
	if wd.NeedsVRAMRoom(req, nil) {
		t.Fatal("expected NeedsVRAMRoom=false when telemetry is unknown")
	}

	wd.SetVRAMRequirementEviction(false)
	wd.gpuMemory = func() []xsysinfo.GPUMemoryInfo { return vramGPUs(4 * giB) }
	if wd.NeedsVRAMRoom(req, nil) {
		t.Fatal("expected NeedsVRAMRoom=false when policy is disabled")
	}
}
