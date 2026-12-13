//go:build linux

package chv

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
)

// The command line of the shares needs no /dev/kvm.
var _ = Describe("the second share of a shared lower tree", func() {
	img := guestImage{Kernel: "/k", Root: "/r"}

	It("is not part of a machine by default", func() {
		args := strings.Join(chArgs("/s", img, state{CPUs: 1, Memory: 1 << 30}), " ")
		Expect(args).To(ContainSubstring("--fs tag=lower,socket=/s/vfs/virtiofs.sock"))
		Expect(args).ToNot(ContainSubstring("delta"))
		Expect(args).ToNot(ContainSubstring("SANDBOX_AGENT_DELTA"))
	})

	It("is a second value of --fs and tells the agent", func() {
		args := strings.Join(chArgs("/s", img, state{CPUs: 1, Memory: 1 << 30, Shared: &sharedbase.Base{}}), " ")
		Expect(args).To(ContainSubstring("--fs tag=lower,socket=/s/vfs/virtiofs.sock tag=delta,socket=/s/vfs-delta/virtiofs.sock"))
		Expect(args).To(ContainSubstring("init=/sbin/sandbox-agent SANDBOX_AGENT_DELTA=1"))
	})

	It("is shared read-only by a virtiofsd of its own", func() {
		b := &Backend{opts: Options{NoBwrap: true}}
		b.bins.Virtiofsd = "/bin/virtiofsd"
		Expect(b.virtiofsdArgv("/s/delta", "/s/vfs-delta")).To(Equal([]string{"/bin/virtiofsd",
			"--socket-path=/s/vfs-delta/virtiofs.sock", "--shared-dir=/s/delta", "--sandbox", "none", "--readonly", "--xattr"}))
	})
})
