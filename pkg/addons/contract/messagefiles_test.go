// SPDX-License-Identifier: MIT
package contract_test

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("Files of a message", func() {
	files := func(n int) []contract.MessageFile {
		out := make([]contract.MessageFile, n)
		for i := range out {
			out[i] = contract.MessageFile{From: "out/a.png"}
		}
		return out
	}
	both := func(f []contract.MessageFile) []error {
		n := contract.NotifyRequest{Text: "hi", Files: f}
		p := contract.ConversationPostRequest{Conversation: "cnv_" + strings.Repeat("a", 20), Text: "hi", Files: f}
		return []error{n.Validate(), p.Validate()}
	}

	It("takes up to ten files, and requests without files as before", func() {
		for _, f := range [][]contract.MessageFile{nil, files(1), files(contract.MaxMessageFiles), {{From: "a/b.log", Name: "schermata é 1.png"}}} {
			for _, err := range both(f) {
				Expect(err).NotTo(HaveOccurred())
			}
		}
		raw, err := json.Marshal(contract.NotifyRequest{Text: "hi"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).NotTo(ContainSubstring("files"))
		Expect(contract.MaxMessageFiles).To(Equal(10))
		Expect(contract.MaxMessageFileBytes).To(Equal(64 << 20))
	})

	DescribeTable("refuses",
		func(f []contract.MessageFile) {
			for _, err := range both(f) {
				Expect(err).To(MatchError(ContainSubstring("files")))
			}
		},
		Entry("eleven files", files(11)),
		Entry("an empty from", []contract.MessageFile{{From: ""}}),
		Entry("a name with a slash", []contract.MessageFile{{From: "a", Name: "x/y.png"}}),
		Entry("a name with a backslash", []contract.MessageFile{{From: "a", Name: `x\y.png`}}),
		Entry("a name with a control character", []contract.MessageFile{{From: "a", Name: "x\ny.png"}}),
		Entry("a name that hides its extension", []contract.MessageFile{{From: "a", Name: "x‮gnp.html"}}),
		Entry("a name that is a parent", []contract.MessageFile{{From: "a", Name: ".."}}),
		Entry("a name that is too long", []contract.MessageFile{{From: "a", Name: strings.Repeat("n", 256)}}),
	)

	It("tells whether the host takes files", func() {
		yes := true
		Expect(contract.DelegationView{}.SupportsMessageFiles()).To(BeFalse())
		Expect(contract.DelegationView{MessageFiles: &yes}.SupportsMessageFiles()).To(BeTrue())
	})
})
