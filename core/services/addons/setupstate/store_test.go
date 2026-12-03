// SPDX-License-Identifier: MIT
package setupstate

import (
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Setup state", func() {
	var (
		file     string
		holds    map[string]string
		pages    map[string]string
		approved map[string]time.Time
		revoked  map[string]bool
		order    []string
		m        *Manager
	)
	open := func() *Manager {
		return Open(file, Source{
			Key:        func(id string) string { return holds[id] },
			Page:       func(id string) string { return pages[id] },
			ApprovedAt: func(id string) time.Time { return approved[id] },
			Revoked:    func(id string) bool { return revoked[id] },
		}, order)
	}
	installed := func(ids ...string) map[string]managedcreds.Installed {
		out := map[string]managedcreds.Installed{}
		for _, id := range ids {
			out[id] = managedcreds.Installed{Key: "k-" + id, Enabled: true}
		}
		return out
	}
	holder := func() string {
		s, ok := m.Status()
		if !ok {
			return ""
		}
		return s.AddonID
	}
	pending := func() bool {
		s, ok := m.Status()
		Expect(ok).To(BeTrue())
		return s.Pending
	}

	BeforeEach(func() {
		file = filepath.Join(GinkgoT().TempDir(), "data", "addon-setup.json")
		holds = map[string]string{"one": "k-one", "two": "k-two"}
		pages = map[string]string{"one": "welcome", "two": "start"}
		approved = map[string]time.Time{"one": time.Unix(200, 0), "two": time.Unix(100, 0)}
		revoked = map[string]bool{}
		order = nil
		m = open()
		m.Sync(installed("one", "two"))
	})

	It("has no holder without a grant", func() {
		holds = map[string]string{}
		Expect(holder()).To(BeEmpty())
		Expect(m.Complete("one", "k-one")).To(MatchError(ErrForbidden))
	})

	It("has no holder when the add-on declares no setup page", func() {
		pages = map[string]string{}
		Expect(holder()).To(BeEmpty())
		Expect(m.Complete("one", "k-one")).To(MatchError(ErrForbidden))
	})

	It("gives an unlisted add-on the page by the earliest approval", func() {
		Expect(holder()).To(Equal("two"))
		Expect(m.Complete("one", "k-one")).To(MatchError(ErrHeld))
		approved["one"] = time.Unix(50, 0)
		Expect(holder()).To(Equal("one"))
	})

	It("breaks a tie of the approvals by ID", func() {
		approved = map[string]time.Time{}
		Expect(holder()).To(Equal("one"))
	})

	It("gives the page to the first of the preinstall file, whatever was approved first", func() {
		order = []string{"one", "two"}
		m = open()
		m.Sync(installed("one", "two"))
		Expect(holder()).To(Equal("one"))
		order = []string{"two"}
		m = open()
		m.Sync(installed("one", "two"))
		Expect(holder()).To(Equal("two"))
		order = []string{"one"}
		approved["two"] = time.Unix(1, 0)
		m = open()
		m.Sync(installed("one", "two"))
		Expect(holder()).To(Equal("one"))
	})

	It("passes over a disabled add-on while another can serve, and still names it when none can", func() {
		order = []string{"one", "two"}
		m = open()
		in := installed("one", "two")
		in["one"] = managedcreds.Installed{Key: "k-one"}
		m.Sync(in)
		Expect(holder()).To(Equal("two"))
		in["two"] = managedcreds.Installed{Key: "k-two"}
		m.Sync(in)
		Expect(holder()).To(Equal("one"))
		Expect(pending()).To(BeTrue())
	})

	It("keeps complete over a restart, and reopen sets it pending again", func() {
		Expect(pending()).To(BeTrue())
		Expect(m.Complete("two", "k-two")).To(Succeed())
		Expect(pending()).To(BeFalse())
		m = open()
		m.Sync(installed("one", "two"))
		Expect(pending()).To(BeFalse())
		Expect(m.Reopen("two", "k-two")).To(Succeed())
		Expect(pending()).To(BeTrue())
		m = open()
		m.Sync(installed("one", "two"))
		Expect(pending()).To(BeTrue())
	})

	It("refuses a package that does not hold the grant", func() {
		Expect(m.Complete("two", "other")).To(MatchError(ErrForbidden))
		Expect(m.Reopen("two", "")).To(MatchError(ErrForbidden))
		Expect(file).NotTo(BeAnExistingFile())
	})

	DescribeTable("forgets that the setup was done",
		func(change func(), restore func()) {
			Expect(m.Complete("two", "k-two")).To(Succeed())
			change()
			restore()
			m.Sync(installed("one", "two"))
			Expect(holder()).To(Equal("two"))
			Expect(pending()).To(BeTrue())
		},
		Entry("on uninstall", func() { m.Sync(installed("one")) }, func() {}),
		Entry("on a package of another key", func() {
			in := installed("one", "two")
			in["two"] = managedcreds.Installed{Key: "k-new", Enabled: true}
			m.Sync(in)
		}, func() {}),
		Entry("on a definite revoke seen by a sync", func() { revoked["two"] = true; m.Sync(installed("one", "two")) }, func() { revoked["two"] = false }),
		Entry("on a definite revoke seen by a grant change", func() { revoked["two"] = true; m.Prune() }, func() { revoked["two"] = false }),
	)

	It("keeps it when the grant cannot be told, and while the add-on is off", func() {
		Expect(m.Complete("two", "k-two")).To(Succeed())
		holds = map[string]string{}
		in := installed("one", "two")
		in["two"] = managedcreds.Installed{Key: "k-two"}
		m.Sync(in)
		m.Prune()
		Expect(holder()).To(BeEmpty())
		holds["two"] = "k-two"
		m.Sync(installed("two"))
		Expect(pending()).To(BeFalse())
	})

	It("starts pending over a damaged file and leaves the file until something is written", func() {
		Expect(os.MkdirAll(filepath.Dir(file), 0o750)).To(Succeed())
		Expect(os.WriteFile(file, []byte("not json"), 0o600)).To(Succeed())
		m = open()
		m.Sync(installed("two"))
		Expect(pending()).To(BeTrue())
		Expect(os.ReadFile(file)).To(Equal([]byte("not json")))
		Expect(m.Complete("two", "k-two")).To(Succeed())
		Expect(pending()).To(BeFalse())
	})
})
