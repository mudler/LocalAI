//go:build linux

// SPDX-License-Identifier: MIT

package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A pending record is left when the owner dies between exec and recording the
// child. It may be dropped only when that child cannot still be running.
var _ = Describe("Recovery of a pending launch record", func() {
	self := func() processIdentity {
		id, e := identity(os.Getpid())
		Expect(e).NotTo(HaveOccurred())
		return id
	}
	open := func(record processIdentity) error {
		record.Pending, record.Incarnation = true, "inc"
		root := realTempDir()
		Expect(os.Chmod(root, 0700)).To(Succeed())
		b, e := json.Marshal(map[string]processIdentity{"a": record})
		Expect(e).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(root, "processes.json"), b, 0600)).To(Succeed())
		l, e := openLedger(root, time.Second)
		if e == nil {
			Expect(l.entries).To(BeEmpty())
			Expect(l.close()).To(Succeed())
		}
		return e
	}

	It("drops a record written before a reboot", func() {
		Expect(open(processIdentity{Boot: "prior-boot"})).To(Succeed())
	})
	It("drops a record whose writer was an init that has ended", func() {
		Expect(open(processIdentity{Boot: self().Boot, OwnerStart: "1"})).To(Succeed())
	})
	It("keeps a record whose writer is the running init", func() {
		Expect(open(processIdentity{Boot: self().Boot, OwnerStart: self().Start})).To(MatchError(ErrRuntime))
	})
	It("keeps a record whose writer was not an init", func() {
		Expect(open(processIdentity{Boot: self().Boot})).To(MatchError(ErrRuntime))
	})
	It("keeps a record with no boot identity", func() {
		Expect(open(processIdentity{OwnerStart: "1"})).To(MatchError(ErrRuntime))
	})
	It("names the writer only when the writer is an init", func() {
		owner := processIdentity{PID: 1, Boot: "boot", Start: "42"}
		Expect(pendingFrom(owner, "inc")).To(Equal(processIdentity{Boot: "boot", Incarnation: "inc", Pending: true, OwnerStart: "42"}))
		owner.PID = 7
		Expect(pendingFrom(owner, "inc").OwnerStart).To(BeEmpty())
	})
})
