// SPDX-License-Identifier: MIT
package packages

import (
	"context"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"os"
	"path/filepath"
)

var _ = Describe("Refused package stages", func() {
	It("discards only the creating installer's unpublished single use stage", func() {
		manifest, e := os.ReadFile("../../../../tests/addons/fixtures/packages/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		i, r := fixture(archive(nil, manifest))
		staged, e := i.Stage(context.Background(), r, nil)
		Expect(e).NotTo(HaveOccurred())
		dir := staged.state.dir
		other := &Installer{}
		Expect(other.Discard(staged)).NotTo(Succeed())
		Expect(dir).To(BeADirectory())
		Expect(i.Discard(staged)).To(Succeed())
		Expect(dir).NotTo(BeADirectory())
		_, e = i.Commit(context.Background(), staged)
		Expect(e).To(HaveOccurred())
		Expect(i.Discard(staged)).NotTo(Succeed())
	})
})

var _ = Describe("failed manual publication", func() {
	It("cleans an unpublished read-only tree on commit error", func() {
		i := &Installer{Root: GinkgoT().TempDir()}
		_, dir, e := i.newStageDir()
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "manifest.json"), nil, 0400)).To(Succeed())
		Expect(os.Chmod(dir, 0500)).To(Succeed())
		st := StagedPackage{&stagedState{owner: i, dir: dir, receipt: PackageReceipt{Verification: ManualVerification}}}
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		_, e = i.CommitManual(cancelled, st, ManualApproval{})
		Expect(e).To(MatchError(context.Canceled))
		Expect(dir).NotTo(BeAnExistingFile())
		_, e = os.Stat(dir)
		Expect(os.IsNotExist(e)).To(BeTrue())
	})
})
