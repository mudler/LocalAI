// SPDX-License-Identifier: MIT
package contract

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("inbox.post request", func() {
	valid := func() InboxPostRequest { return InboxPostRequest{Title: "Report ready"} }

	It("takes a plain title and fills the default status", func() {
		r := valid()
		Expect(r.Validate()).To(Succeed())
		Expect(r.Status).To(Equal(InboxStatusOK))
	})

	DescribeTable("takes a page of the add-on",
		func(page string) {
			r := valid()
			r.Page = page
			Expect(r.Validate()).To(Succeed())
		},
		Entry("a page", "runs"),
		Entry("a nested path", "runs/42/log"),
		Entry("a query", "runs?id=42&tab=a%20b"),
		Entry("a dot inside a segment", "files/a.txt"),
	)

	DescribeTable("refuses a link that could leave the add-on's pages",
		func(page string) {
			r := valid()
			r.Page = page
			Expect(r.Validate()).To(MatchError(ContainSubstring("page")))
		},
		Entry("an http URL", "https://example.com/x"),
		Entry("a javascript URL", "javascript:alert(1)"),
		Entry("a data URL", "data:text/html,x"),
		Entry("a protocol relative URL", "//example.com"),
		Entry("an absolute path", "/app/settings"),
		Entry("a parent segment", "runs/../../settings"),
		Entry("a leading parent", "../other/runs"),
		Entry("a dot segment", "runs/./x"),
		Entry("an encoded parent", "runs/%2e%2e/x"),
		Entry("a backslash", `runs\..\x`),
		Entry("an empty segment", "runs//x"),
		Entry("a trailing slash", "runs/"),
		Entry("a fragment", "runs#x"),
		Entry("a space", "runs x"),
		Entry("a control character", "runs\nx"),
		Entry("only a query", "?a=1"),
	)

	DescribeTable("refuses what is not plain capped text, a known status or a sound key",
		func(change func(*InboxPostRequest)) {
			r := valid()
			change(&r)
			Expect(r.Validate()).To(HaveOccurred())
		},
		Entry("no title", func(r *InboxPostRequest) { r.Title = "" }),
		Entry("a blank title", func(r *InboxPostRequest) { r.Title = "   " }),
		Entry("a long title", func(r *InboxPostRequest) { r.Title = strings.Repeat("é", 141) }),
		Entry("a title of two lines", func(r *InboxPostRequest) { r.Title = "a\nb" }),
		Entry("a hidden character", func(r *InboxPostRequest) { r.Title = "a‮b" }),
		Entry("a long body", func(r *InboxPostRequest) { r.Body = strings.Repeat("é", 321) }),
		Entry("a control character in the body", func(r *InboxPostRequest) { r.Body = "a\x00b" }),
		Entry("an unknown status", func(r *InboxPostRequest) { r.Status = "urgent" }),
		Entry("a key with a slash", func(r *InboxPostRequest) { r.Key = "a/b" }),
		Entry("a long key", func(r *InboxPostRequest) { r.Key = strings.Repeat("a", 65) }),
		Entry("announce without a key", func(r *InboxPostRequest) { r.Announce = true }),
		Entry("a bad delegation", func(r *InboxPostRequest) { r.Delegation = "dlg_x" }),
		Entry("withdraw without a key", func(r *InboxPostRequest) { *r = InboxPostRequest{Withdraw: true} }),
		Entry("withdraw with a title", func(r *InboxPostRequest) { r.Key, r.Withdraw = "k", true }),
	)

	It("takes a withdraw of a key alone", func() {
		r := InboxPostRequest{Key: "report", Withdraw: true}
		Expect(r.Validate()).To(Succeed())
	})
})
