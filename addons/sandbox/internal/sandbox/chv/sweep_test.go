//go:build unix

package chv

import (
	"os"
	"path/filepath"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("sweepOnce", func() {
	mkdirs := func(root string, names ...string) {
		GinkgoHelper()
		for _, n := range names {
			Expect(os.MkdirAll(filepath.Join(root, n, "lower"), 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(root, n, "upper.ext4"), []byte("disk"), 0o600)).To(Succeed())
		}
	}
	names := func(root string) []string {
		GinkgoHelper()
		ents, err := os.ReadDir(root)
		Expect(err).To(Succeed())
		var out []string
		for _, e := range ents {
			out = append(out, e.Name())
		}
		return out
	}

	It("removes the session folders that an earlier process left and nothing else", func() {
		dir := GinkgoT().TempDir()
		mkdirs(dir, "0123456789ab", "cafebabe0042", "not-a-session", "0123456789")
		Expect(os.WriteFile(filepath.Join(dir, "abcdefabcdef"), nil, 0o600)).To(Succeed())

		Expect(sweepOnce(dir)).To(Succeed())
		Expect(names(dir)).To(ConsistOf("not-a-session", "0123456789", "abcdefabcdef"))
	})

	It("sweeps a folder once per process, so later backends keep the live sandboxes", func() {
		dir := GinkgoT().TempDir()
		Expect(sweepOnce(dir)).To(Succeed())
		mkdirs(dir, "0123456789ab")

		Expect(sweepOnce(dir)).To(Succeed())
		Expect(names(dir)).To(ConsistOf("0123456789ab"), "a second backend removed a sandbox of the first")
	})

	It("keeps the folders while another process holds the state folder", func() {
		dir := GinkgoT().TempDir()
		mkdirs(dir, "0123456789ab")
		other, err := os.Open(dir)
		Expect(err).To(Succeed())
		Expect(syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)).To(Succeed())

		Expect(sweepOnce(dir)).To(Succeed())
		Expect(names(dir)).To(ConsistOf("0123456789ab"), "the sweep removed a folder of a live process")

		// Once the other process is gone, the next start sweeps.
		Expect(other.Close()).To(Succeed())
		Expect(sweepOnce(dir)).To(Succeed())
		Expect(names(dir)).To(BeEmpty())
	})
})
