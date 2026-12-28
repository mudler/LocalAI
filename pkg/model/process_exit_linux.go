//go:build linux

package model

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// The process manager reads the exit code and drops the signal that ended a
// process. Linux 6.15 and later tell the exit status of a process that was
// already waited for, through a file descriptor that was opened while it ran.
const (
	pidfdGetInfo  = 0xc040ff0b // _IOWR(0xFF, 11, struct pidfd_info), first version
	pidfdInfoExit = 1 << 3
)

// pidfdInfo is the first version of struct pidfd_info of linux/pidfd.h.
type pidfdInfo struct {
	mask     uint64
	cgroupID uint64
	ids      [11]uint32
	exitCode int32
}

// exitProbe learns which signal ended a process.
type exitProbe struct{ fd int }

func newExitProbe(pid int) *exitProbe {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil
	}
	return &exitProbe{fd: fd}
}

// signal returns the name of the signal that ended the process, or "" when the
// kernel does not tell it. Call it once, after the process was waited for.
func (p *exitProbe) signal() string {
	if p == nil {
		return ""
	}
	defer func() { _ = unix.Close(p.fd) }()
	info := pidfdInfo{mask: pidfdInfoExit}
	// #nosec G103 -- the ioctl takes a pointer to a struct of a fixed layout.
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(p.fd), pidfdGetInfo, uintptr(unsafe.Pointer(&info)))
	if errno != 0 || info.mask&pidfdInfoExit == 0 {
		return ""
	}
	status := unix.WaitStatus(info.exitCode)
	if !status.Signaled() {
		return ""
	}
	return unix.SignalName(status.Signal())
}
