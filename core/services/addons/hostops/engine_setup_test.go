// SPDX-License-Identifier: MIT
package hostops

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons/setupstate"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeSetup struct {
	calls []string
	err   error
}

func (f *fakeSetup) Complete(addonID, key string) error {
	f.calls = append(f.calls, "complete "+addonID+" "+key)
	return f.err
}

func (f *fakeSetup) Reopen(addonID, key string) error {
	f.calls = append(f.calls, "reopen "+addonID+" "+key)
	return f.err
}

var _ = Describe("Setup operations", func() {
	const addon = "fixture-distro"
	var (
		f       *fixture
		store   *fakeSetup
		audited []string
		auditor error
		auth    scopedLive
	)
	BeforeEach(func() {
		store, audited, auditor = &fakeSetup{}, nil, nil
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterSetup(f.b, store, func(op, addonID, target, _, outcome string) error {
			audited = append(audited, op+" "+addonID+" ["+target+"] "+outcome)
			return auditor
		})).To(Succeed())
		auth = scopedLive{
			liveAuthority: &liveAuthority{grants: map[string]Reason{OpSetupComplete: ReasonNone, OpSetupReopen: ReasonNone}},
			scope:         CredentialScope{Key: "k1"},
		}
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
	})
	call := func(op, args string) (int, string) {
		status, out := f.call("secret", "background", op, args)
		body, err := json.Marshal(out)
		Expect(err).NotTo(HaveOccurred())
		return status, string(body)
	}

	DescribeTable("changes the state for the package that calls and records it",
		func(op, did, answer string) {
			status, body := call(op, `{}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(answer))
			Expect(store.calls).To(Equal([]string{did + " " + addon + " k1"}))
			Expect(audited).To(Equal([]string{op + " " + addon + " [] requested", op + " " + addon + " [] done"}))
		},
		Entry("complete", OpSetupComplete, "complete", `"pending":false`),
		Entry("reopen", OpSetupReopen, "reopen", `"pending":true`),
	)

	It("takes no argument, such as a page or another add-on", func() {
		status, body := call(OpSetupComplete, `{"addonId":"other"}`)
		Expect(status).To(Equal(http.StatusBadRequest), body)
		Expect(store.calls).To(BeEmpty())
		Expect(audited).To(BeEmpty())
	})

	It("is a privileged System operation of the host", func() {
		for _, op := range []string{OpSetupComplete, OpSetupReopen} {
			Expect(Privileged(op)).To(BeTrue())
			Expect(SupportedOperations()).To(ContainElement(op))
			Expect(f.b.specs[op].System).To(BeTrue())
			Expect(f.b.specs[op].Idempotent).To(BeFalse())
			_, _, _, ok := DescribeOperation(op)
			Expect(ok).To(BeTrue())
		}
	})

	It("changes nothing for the candidate of an upgrade", func() {
		f.b.SetCandidate(func(string, uint64) (string, string, bool) { return "u1", "id", true })
		for _, op := range []string{OpSetupComplete, OpSetupReopen} {
			status, body := call(op, `{}`)
			Expect(status).To(Equal(http.StatusConflict), body)
			Expect(body).To(ContainSubstring(`"code":"not_committed"`))
		}
		Expect(store.calls).To(BeEmpty())
	})

	It("changes nothing that cannot be recorded", func() {
		auditor = errors.New("disk full")
		status, _ := call(OpSetupComplete, `{}`)
		Expect(status).NotTo(Equal(http.StatusOK))
		Expect(store.calls).To(BeEmpty())
	})

	DescribeTable("answers and records how the store refused",
		func(err error, status int, text, outcome string) {
			store.err = err
			got, body := call(OpSetupComplete, `{}`)
			Expect(got).To(Equal(status), body)
			Expect(body).To(ContainSubstring(text))
			Expect(body).NotTo(ContainSubstring("/secret/path"))
			Expect(audited).To(ContainElement(HaveSuffix(outcome)))
		},
		Entry("another holder", setupstate.ErrHeld, http.StatusConflict, "another add-on holds the setup page", "refused"),
		Entry("no right any more", setupstate.ErrForbidden, http.StatusForbidden, "not allowed", "refused"),
		Entry("a failed write", errors.New("write /secret/path"), http.StatusServiceUnavailable, "unavailable", "failed"),
	)

	It("records the refusal of a package with no identity", func() {
		auth.scope.Key = ""
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpSetupComplete, `{}`)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(store.calls).To(BeEmpty())
		Expect(audited).To(HaveLen(2))
	})

	It("answers unavailable where nothing keeps the state", func() {
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterSetup(f.b, nil, nil)).To(Succeed())
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpSetupReopen, `{}`)
		Expect(status).To(Equal(http.StatusServiceUnavailable))
	})
})
