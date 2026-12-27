package xsysinfo

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/mudler/xlog"
	"golang.org/x/sys/unix"
)

// appleGPUMemoryLimit returns how much of the RAM the GPU of this Mac can use.
func appleGPUMemoryLimit(ram uint64) uint64 {
	// Read on every call: the user can change it while LocalAI runs.
	var wiredLimitMB uint64
	if raw, err := unix.SysctlRaw("iogpu.wired_limit_mb"); err == nil {
		wiredLimitMB, _ = sysctlCounter(raw)
	}
	return appleWiredLimit(ram, wiredLimitMB, metalWorkingSetSize)
}

// metalWorkingSetSize asks Metal for recommendedMaxWorkingSetSize, and returns
// 0 when it cannot. It goes through purego because the release binaries are
// built with CGO_ENABLED=0.
var metalWorkingSetSize = sync.OnceValue(func() (size uint64) {
	defer func() {
		// purego panics on a missing symbol.
		if r := recover(); r != nil {
			xlog.Warn("Could not ask Metal for the GPU memory limit; assuming two thirds of the RAM", "error", fmt.Sprint(r))
			size = 0
		}
	}()
	lib, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		xlog.Warn("Could not load Metal; assuming the GPU can use two thirds of the RAM", "error", err)
		return 0
	}
	var createDevice func() objc.ID
	purego.RegisterLibFunc(&createDevice, lib, "MTLCreateSystemDefaultDevice")
	device := createDevice()
	if device == 0 {
		xlog.Warn("Metal reports no GPU; assuming the GPU can use two thirds of the RAM")
		return 0
	}
	defer device.Send(objc.RegisterName("release"))
	return objc.Send[uint64](device, objc.RegisterName("recommendedMaxWorkingSetSize"))
})
