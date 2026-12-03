// SPDX-License-Identifier: MIT
package tools_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/gmail/gmailtest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("a history record that adds more messages than a poll holds", func() {
	It("reports all of them over the next polls, each once", func() {
		srv, h := watchRig("ALL")
		start, err := h.poll("ALL", "")
		Expect(err).NotTo(HaveOccurred())
		total := 2*contract.MaxPollEvents + 7
		var ms []gmailtest.Message
		for i := range total {
			ms = append(ms, gmailtest.Message{Payload: &gmailtest.Part{MimeType: "text/plain", Data: []byte("x"),
				Headers: []gmailtest.Header{{Name: "Subject", Value: fmt.Sprint(i)}}}})
		}
		srv.AddMessagesAtOnce(ms...)
		arrive(srv, "after")
		seen := map[string]bool{}
		cursor := start.Cursor
		for range 6 {
			got, err := h.poll("ALL", cursor)
			Expect(err).NotTo(HaveOccurred())
			Expect(len(got.Events)).To(BeNumerically("<=", contract.MaxPollEvents))
			for _, e := range got.Events {
				Expect(seen[e.DedupeKey]).To(BeFalse(), "%s twice", e.DedupeKey)
				seen[e.DedupeKey] = true
			}
			cursor = got.Cursor
		}
		Expect(seen).To(HaveLen(total + 1))
	})
})
