// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Privacy level of a request", func() {
	envelope := func(p string) Envelope {
		return Envelope{
			Request:   Request{AddonID: "sample", OperationID: "op", Generation: 1, Action: "read", Arguments: json.RawMessage(`{}`), Privacy: p},
			Authority: Authority{Actor: Actor{UserID: "alice", CredentialID: "key", Mode: "named-user"}, Scope: "read", ExpiresAt: time.Now().Add(time.Minute)},
		}
	}

	DescribeTable("keeps content only when the level allows it",
		func(p string, keeps bool) {
			Expect(Request{Privacy: p}.KeepsContent()).To(Equal(keeps))
		},
		Entry("a request with no level keeps content", "", true),
		Entry("a memory-off request keeps content", PrivacyMemoryOff, true),
		Entry("a zero-retention request keeps nothing", PrivacyZeroRetention, false),
		Entry("a request with an unknown level keeps nothing", "paranoid", false),
	)

	It("accepts the known levels and refuses any other value", func() {
		for _, p := range []string{"", PrivacyMemoryOff, PrivacyZeroRetention} {
			Expect(envelope(p).Validate(time.Now(), DefaultLimits())).To(Succeed(), p)
		}
		Expect(envelope("normal").Validate(time.Now(), DefaultLimits())).To(MatchError("invalid privacy level"))
		b, e := json.Marshal(envelope(PrivacyZeroRetention))
		Expect(e).NotTo(HaveOccurred())
		var back Envelope
		Expect(json.Unmarshal(b, &back)).To(Succeed())
		Expect(back.Request.Privacy).To(Equal(PrivacyZeroRetention))
		b, e = json.Marshal(envelope(""))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(b)).NotTo(ContainSubstring("privacy"), "a normal request has no field, so an older add-on reads it")
	})

	It("is a host feature level of its own", func() {
		Expect(HostFeatureLevel).To(BeNumerically(">=", PrivacyFeatureLevel))
	})
})
