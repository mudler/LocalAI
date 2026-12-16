// SPDX-License-Identifier: MIT
package watch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/mail/mailtest"
)

var _ = Describe("a server that sends no UIDNEXT", func() {
	It("starts after the newest message, not with the whole folder", func() {
		srv, w, cred := rig()
		c := credentialed{w, cred}
		srv.OmitUIDNext()
		srv.Deliver("ann", "INBOX", mailtest.Plain("old@example.org", "Old", "before"))
		start := poll(c, "")
		Expect(poll(c, start.Cursor).Events).To(BeEmpty())
		srv.Deliver("ann", "INBOX", mailtest.Plain("new@example.org", "New", "after"))
		Expect(poll(c, start.Cursor).Events).To(HaveLen(1))
	})

	It("takes the first message of an empty folder", func() {
		srv, w, cred := rig()
		c := credentialed{w, cred}
		srv.OmitUIDNext()
		start := poll(c, "")
		srv.Deliver("ann", "INBOX", mailtest.Plain("new@example.org", "New", "after"))
		Expect(poll(c, start.Cursor).Events).To(HaveLen(1))
	})
})
