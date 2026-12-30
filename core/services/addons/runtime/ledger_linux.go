//go:build linux

// SPDX-License-Identifier: MIT
package runtime

import (
	"context"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// requireHandleSupport proves pidfd support, which recovery needs.
func requireHandleSupport() error {
	fd, e := unix.PidfdOpen(os.Getpid(), 0)
	if e != nil {
		return e
	}
	_ = unix.Close(fd)
	return nil
}

func identity(pid int) (processIdentity, error) {
	boot, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil {
		return processIdentity{}, e
	}
	b, e := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if e != nil {
		return processIdentity{}, e
	}
	end := strings.LastIndex(string(b), ")")
	if end < 0 {
		return processIdentity{}, ErrRuntime
	}
	f := strings.Fields(string(b)[end+1:])
	if len(f) < 20 {
		return processIdentity{}, ErrRuntime
	}
	if _, e = strconv.ParseUint(f[19], 10, 64); e != nil {
		return processIdentity{}, ErrRuntime
	}
	return processIdentity{PID: pid, Boot: strings.TrimSpace(string(boot)), Start: f[19]}, nil
}

// pendingIdentity is the record that precedes exec.
func pendingIdentity(incarnation string) (processIdentity, error) {
	self, e := identity(os.Getpid())
	if e != nil {
		return processIdentity{}, e
	}
	return pendingFrom(self, incarnation), nil
}

func pendingFrom(owner processIdentity, incarnation string) processIdentity {
	p := processIdentity{Boot: owner.Boot, Incarnation: incarnation, Pending: true}
	if owner.PID == 1 {
		p.OwnerStart = owner.Start
	}
	return p
}

// recoverPending accepts a pending record only when the process it may stand
// for cannot be running: the host has rebooted, or the writer was an init that
// has ended. In every other case the child has no recorded identity, so
// recovery stays fenced.
func recoverPending(p processIdentity) error {
	if p.Boot == "" {
		return ErrRuntime
	}
	self, e := identity(os.Getpid())
	if e != nil {
		return e
	}
	if p.Boot != self.Boot || (p.OwnerStart != "" && p.OwnerStart != self.Start) {
		return nil
	}
	return ErrRuntime
}

func recoverProcess(ctx context.Context, p processIdentity) error {
	if p.Pending {
		return recoverPending(p)
	}
	if p.PID <= 0 || p.Start == "" || p.Boot == "" || p.Incarnation == "" {
		return ErrRuntime
	}
	// Open the handle BEFORE reading identity. If the PID exits/recycles while
	// checking /proc, this handle still refers only to the process we opened.
	fd, e := unix.PidfdOpen(p.PID, 0)
	// ESRCH: no process has the PID any more. ENOENT: the PID is now a thread
	// that is not a thread-group leader, often a thread of this very process
	// after a container restart, when PIDs start again from 1. Neither can be
	// the add-on process that was recorded, so there is nothing to recover.
	if errors.Is(e, unix.ESRCH) || errors.Is(e, unix.ENOENT) {
		return nil
	}
	if e != nil {
		return e
	}
	defer func() { _ = unix.Close(fd) }()
	now, e := identity(p.PID)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if now.Boot != p.Boot || now.Start != p.Start {
		return nil
	}
	if e = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); e != nil && !errors.Is(e, unix.ESRCH) {
		return e
	}
	if fd < 0 || fd > math.MaxInt32 {
		return ErrRuntime
	}
	for {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, e := unix.Poll(fds, 10)
		if e != nil && !errors.Is(e, unix.EINTR) {
			return e
		}
		if n > 0 && fds[0].Revents&unix.POLLIN != 0 {
			return nil
		}
		if e = ctx.Err(); e != nil {
			return e
		}
	}
}
