// SPDX-License-Identifier: MIT
package userlimit

import (
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Manager", func() {
	var (
		path    string
		keys    map[string]string
		revoked map[string]bool
		m       *Manager
	)
	open := func() *Manager {
		return Open(path, func(id string) string { return keys[id] }, func(id string) bool { return revoked[id] })
	}
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "limits", "userlimit.json")
		keys = map[string]string{"a": "ka", "b": "kb"}
		revoked = map[string]bool{}
		m = open()
	})

	It("has no limit when empty", func() {
		Expect(m.Max()).To(BeZero())
		Expect(m.For("a")).To(BeZero())
	})

	It("keeps a limit across a reload and forgets it when cleared", func() {
		Expect(m.Set("a", "ka", 50)).To(Succeed())
		reloaded := open()
		Expect(reloaded.Max()).To(Equal(50))
		Expect(reloaded.For("a")).To(Equal(50))
		Expect(reloaded.Clear("a")).To(Succeed())
		Expect(open().Max()).To(BeZero())
		Expect(path).NotTo(BeAnExistingFile())
	})

	It("lets the lowest limit win and keeps the other when one is cleared", func() {
		Expect(m.Set("a", "ka", 50)).To(Succeed())
		Expect(m.Set("b", "kb", 20)).To(Succeed())
		Expect(m.Max()).To(Equal(20))
		Expect(m.For("a")).To(Equal(50))
		Expect(m.Clear("b")).To(Succeed())
		Expect(m.Max()).To(Equal(50))
		Expect(open().Max()).To(Equal(50))
	})

	It("replaces the value of the same add-on", func() {
		Expect(m.Set("a", "ka", 50)).To(Succeed())
		Expect(m.Set("a", "ka", 70)).To(Succeed())
		Expect(m.Max()).To(Equal(70))
	})

	It("refuses a write by another package key for the same add-on", func() {
		Expect(m.Set("a", "ka", 50)).To(Succeed())
		keys["a"] = "other"
		Expect(m.Set("a", "other", 10)).To(MatchError(ErrForbidden))
		Expect(m.Set("a", "", 10)).To(MatchError(ErrForbidden))
		Expect(m.Set("a", "ka", 10)).To(MatchError(ErrForbidden))
		Expect(m.For("a")).To(Equal(50))
	})

	It("refuses a package that does not hold the operation", func() {
		Expect(m.Set("c", "kc", 10)).To(MatchError(ErrForbidden))
	})

	DescribeTable("refuses a value out of range", func(v int) {
		Expect(m.Set("a", "ka", v)).To(MatchError(ErrRange))
		Expect(m.Max()).To(BeZero())
	}, Entry("zero", 0), Entry("negative", -1), Entry("too large", MaxLimit+1))

	It("reads a damaged file as no limit", func() {
		Expect(m.Set("a", "ka", 5)).To(Succeed())
		Expect(osWrite(path, "{not json")).To(Succeed())
		Expect(open().Max()).To(BeZero())
	})

	Describe("when add-ons change", func() {
		BeforeEach(func() {
			Expect(m.Set("a", "ka", 50)).To(Succeed())
			Expect(m.Set("b", "kb", 20)).To(Succeed())
		})

		It("clears the limit of an add-on that is uninstalled or off", func() {
			m.Sync(map[string]managedcreds.Installed{"a": {Key: "ka", Enabled: true}})
			Expect(m.For("b")).To(BeZero())
			Expect(m.Max()).To(Equal(50))
			Expect(open().Max()).To(Equal(50))
			m.Sync(map[string]managedcreds.Installed{"a": {Key: "ka", Enabled: false}})
			Expect(m.Max()).To(BeZero())
			Expect(path).NotTo(BeAnExistingFile())
		})

		It("clears the limit of a package with another key", func() {
			m.Sync(map[string]managedcreds.Installed{"a": {Key: "ka", Enabled: true}, "b": {Key: "new", Enabled: true}})
			Expect(m.For("b")).To(BeZero())
			Expect(m.For("a")).To(Equal(50))
		})

		It("clears the limit of an add-on whose grant is revoked", func() {
			revoked["b"] = true
			m.Prune()
			Expect(m.For("b")).To(BeZero())
			Expect(m.Max()).To(Equal(50))
		})
	})
})

func osWrite(path, text string) error { return os.WriteFile(path, []byte(text), 0o600) }
