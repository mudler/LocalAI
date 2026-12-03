// SPDX-License-Identifier: MIT
//go:build linux

package distribution_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/sys/unix"
)

// outerNetnsEnv is set in the copy of the test binary that runs in its own
// network namespace. It holds the namespace of the parent, so a spec can tell
// that the server is not in it.
const outerNetnsEnv = "LOCALAI_DISTRIBUTION_OUTER_NETNS"

// TestMain runs the suite again in a new user and network namespace that has
// only a loopback interface. The servers, the registry and the proxy of the
// suite all run in it, so "no network" is a machine with no route out, not
// only a proxy that says no. A user namespace needs no privilege; where the
// system forbids it the suite fails and says how to allow it. These
// namespaces exist only on Linux, so the suite builds only there.
func TestMain(m *testing.M) {
	if os.Getenv(outerNetnsEnv) == "" && !slices.ContainsFunc(os.Args, func(a string) bool { return strings.HasPrefix(a, "-ginkgo.dry-run") }) {
		os.Exit(runIsolated())
	}
	if os.Getenv(outerNetnsEnv) != "" {
		if err := loopbackUp(); err != nil {
			fmt.Fprintln(os.Stderr, "distribution suite: cannot bring the loopback interface up:", err)
			os.Exit(2)
		}
		// The servers that the suite starts get no capability.
		_ = unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0)
	}
	os.Exit(m.Run())
}

func runIsolated() int {
	outer, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		fmt.Fprintln(os.Stderr, "distribution suite: cannot read the network namespace:", err)
		return 2
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "distribution suite:", err)
		return 2
	}
	cmd := exec.Command(self, os.Args[1:]...) // #nosec G204 -- the test binary itself
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), outerNetnsEnv+"="+outer)
	uid, gid := os.Getuid(), os.Getgid()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: uid, HostID: uid, Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: gid, HostID: gid, Size: 1}},
		AmbientCaps: []uintptr{unix.CAP_NET_ADMIN},
		Pdeathsig:   syscall.SIGKILL,
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, `distribution suite: cannot start the suite in its own network namespace: %v
The suite needs unprivileged user namespaces. On Ubuntu 24.04 run
  sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0
and in a container use --security-opt seccomp=unconfined --security-opt apparmor=unconfined.
`, err)
		return 2
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	go func() {
		for s := range signals {
			_ = cmd.Process.Signal(s)
		}
	}()
	err = cmd.Wait()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		if code := exit.ExitCode(); code >= 0 {
			return code
		}
		return 1
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "distribution suite:", err)
		return 2
	}
	return 0
}

// loopbackUp sets the lo interface of this namespace up: a new namespace has
// it down.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return err
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	return unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr)
}

func TestDistributionAddons(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Distribution add-ons on the real server")
}

var _ = BeforeSuite(setupWorld)
