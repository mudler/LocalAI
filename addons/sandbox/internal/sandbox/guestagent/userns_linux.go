package guestagent

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// The numbers of the seccomp interface that package syscall does not have.
const (
	prSetSeccomp      = 22
	seccompModeFilter = 2
	seccompRetAllow   = 0x7fff0000
	seccompRetErrno   = 0x00050000
	sysClone3         = 435 // the same on amd64 and arm64
	x32Bit            = 0x40000000

	// Offsets in struct seccomp_data. The first argument is read by its low
	// half: both architectures are little-endian.
	seccompNr, seccompArch, seccompArg0 = 0, 4, 16
)

var auditArch = map[string]uint32{"amd64": 0xc000003e, "arm64": 0xc00000b7}

// userNamespaceFilter is a seccomp filter under which no process makes a user
// namespace: unshare and clone with CLONE_NEWUSER fail with EPERM. The flags
// of clone3 are in memory, which a filter cannot read, so it fails with
// ENOSYS and the C library uses clone instead. A call of another
// architecture, whose numbers differ, fails too.
func userNamespaceFilter(arch uint32) []syscall.SockFilter {
	const (
		load = syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS
		ret  = syscall.BPF_RET | syscall.BPF_K
		jeq  = syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K
		jge  = syscall.BPF_JMP | syscall.BPF_JGE | syscall.BPF_K
		jset = syscall.BPF_JMP | syscall.BPF_JSET | syscall.BPF_K
	)
	stmt := func(code uint16, k uint32) syscall.SockFilter { return syscall.SockFilter{Code: code, K: k} }
	jump := func(code uint16, k uint32, jt, jf uint8) syscall.SockFilter {
		return syscall.SockFilter{Code: code, K: k, Jt: jt, Jf: jf}
	}
	return []syscall.SockFilter{
		stmt(load, seccompArch),
		jump(jeq, arch, 1, 0),
		stmt(ret, seccompRetErrno|uint32(syscall.EPERM)),
		stmt(load, seccompNr),
		jump(jge, x32Bit, 1, 0),
		jump(jeq, sysClone3, 0, 1),
		stmt(ret, seccompRetErrno|uint32(syscall.ENOSYS)),
		jump(jeq, uint32(syscall.SYS_UNSHARE), 1, 0),
		jump(jeq, uint32(syscall.SYS_CLONE), 0, 3),
		stmt(load, seccompArg0),
		jump(jset, syscall.CLONE_NEWUSER, 0, 1),
		stmt(ret, seccompRetErrno|uint32(syscall.EPERM)),
		stmt(ret, seccompRetAllow),
	}
}

// DenyUserNamespaces sets userNamespaceFilter on every thread of this process.
// Every process it starts inherits it. The process needs no_new_privs or
// CAP_SYS_ADMIN, and a binary without cgo.
func (RealSys) DenyUserNamespaces() error {
	arch, ok := auditArch[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("no seccomp filter for %s", runtime.GOARCH)
	}
	filter := userNamespaceFilter(arch)
	prog := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} // #nosec G115 -- a few instructions
	_, _, e := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, prSetSeccomp, seccompModeFilter, uintptr(unsafe.Pointer(&prog)), 0, 0, 0)
	runtime.KeepAlive(filter)
	if e != 0 {
		return fmt.Errorf("deny user namespaces: %w", e)
	}
	return nil
}
