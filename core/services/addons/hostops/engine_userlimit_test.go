// SPDX-License-Identifier: MIT
package hostops

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons/userlimit"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeUserLimit struct {
	calls []string
	max   map[string]int
	err   error
}

func (f *fakeUserLimit) Set(addonID, key string, max int) error {
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, "set "+addonID+" "+key)
	f.max[addonID] = max
	return nil
}

func (f *fakeUserLimit) Clear(addonID string) error {
	if f.err != nil {
		return f.err
	}
	f.calls = append(f.calls, "clear "+addonID)
	delete(f.max, addonID)
	return nil
}

func (f *fakeUserLimit) For(addonID string) int { return f.max[addonID] }

var _ = Describe("User limit operations", func() {
	const addon = "fixture-distro"
	var (
		f       *fixture
		store   *fakeUserLimit
		audited []string
		auditor error
		auth    scopedLive
	)
	BeforeEach(func() {
		store, audited, auditor = &fakeUserLimit{max: map[string]int{"other": 3}}, nil, nil
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterUserLimit(f.b, store, func(op, addonID, target, _, outcome string) error {
			audited = append(audited, op+" "+addonID+" ["+target+"] "+outcome)
			return auditor
		})).To(Succeed())
		auth = scopedLive{
			liveAuthority: &liveAuthority{grants: map[string]Reason{OpUsersLimitSet: ReasonNone, OpUsersLimitClear: ReasonNone, OpUsersLimitStatus: ReasonNone}},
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

	It("sets the limit for the package that calls and records it", func() {
		status, body := call(OpUsersLimitSet, `{"max":25}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"max":25`))
		Expect(store.calls).To(Equal([]string{"set " + addon + " k1"}))
		Expect(audited).To(Equal([]string{
			"users.limit.set " + addon + " [max 25] requested",
			"users.limit.set " + addon + " [max 25] done",
		}))
	})

	It("accepts the bounds", func() {
		for _, v := range []string{"1", "1000000"} {
			status, body := call(OpUsersLimitSet, `{"max":`+v+`}`)
			Expect(status).To(Equal(http.StatusOK), body)
		}
	})

	DescribeTable("refuses a bad max and records nothing",
		func(args string) {
			status, body := call(OpUsersLimitSet, args)
			Expect(status).To(Equal(http.StatusBadRequest), body)
			Expect(store.calls).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		},
		Entry("zero", `{"max":0}`),
		Entry("negative", `{"max":-1}`),
		Entry("too large", `{"max":2000000}`),
		Entry("a string", `{"max":"5"}`),
		Entry("a fraction", `{"max":1.5}`),
		Entry("nothing", `{}`),
		Entry("an unknown field", `{"max":5,"addonId":"other"}`),
	)

	It("clears the limit of the add-on only", func() {
		store.max[addon] = 9
		status, body := call(OpUsersLimitClear, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"max":0`))
		Expect(store.calls).To(Equal([]string{"clear " + addon}))
		Expect(store.max).To(Equal(map[string]int{"other": 3}))
		Expect(audited).To(Equal([]string{"users.limit.clear " + addon + " [] requested", "users.limit.clear " + addon + " [] done"}))
	})

	It("answers the own value in status, and 0 when there is none", func() {
		status, body := call(OpUsersLimitStatus, `{}`)
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"max":0`))
		store.max[addon] = 12
		_, body = call(OpUsersLimitStatus, `{}`)
		Expect(body).To(ContainSubstring(`"max":12`))
		Expect(audited).To(BeEmpty())
	})

	It("is a privileged System operation of the host", func() {
		for _, op := range []string{OpUsersLimitSet, OpUsersLimitClear, OpUsersLimitStatus} {
			Expect(Privileged(op)).To(BeTrue())
			Expect(SupportedOperations()).To(ContainElement(op))
			Expect(f.b.specs[op].System).To(BeTrue())
			_, _, _, ok := DescribeOperation(op)
			Expect(ok).To(BeTrue())
		}
		title, text, _, _ := DescribeOperation(OpUsersLimitSet)
		Expect(title).To(Equal("Limit the number of accounts"))
		Expect(text).To(Equal("Set the most accounts this server allows; new sign-ups are refused above it. Existing accounts are kept."))
		Expect(f.b.specs[OpUsersLimitSet].Scope).To(Equal("apply"))
		Expect(f.b.specs[OpUsersLimitClear].Scope).To(Equal("apply"))
		Expect(f.b.specs[OpUsersLimitStatus].Scope).To(Equal("read"))
	})

	It("denies an add-on that holds no grant", func() {
		for _, op := range []string{OpUsersLimitSet, OpUsersLimitClear, OpUsersLimitStatus} {
			auth.set(op, ReasonNotGranted)
		}
		status, _ := call(OpUsersLimitSet, `{"max":5}`)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(store.calls).To(BeEmpty())
		Expect(audited).To(BeEmpty())
	})

	It("changes nothing for the candidate of an upgrade", func() {
		f.b.SetCandidate(func(string, uint64) (string, string, bool) { return "u1", "id", true })
		status, body := call(OpUsersLimitSet, `{"max":5}`)
		Expect(status).To(Equal(http.StatusConflict), body)
		Expect(body).To(ContainSubstring(`"code":"not_committed"`))
		Expect(store.calls).To(BeEmpty())
	})

	It("changes nothing that cannot be recorded", func() {
		auditor = errors.New("disk full")
		status, _ := call(OpUsersLimitSet, `{"max":5}`)
		Expect(status).NotTo(Equal(http.StatusOK))
		Expect(store.calls).To(BeEmpty())
	})

	DescribeTable("answers and records how the store refused",
		func(err error, status int, outcome string) {
			store.err = err
			got, body := call(OpUsersLimitSet, `{"max":5}`)
			Expect(got).To(Equal(status), body)
			Expect(body).NotTo(ContainSubstring("/secret/path"))
			Expect(audited).To(ContainElement(HaveSuffix(outcome)))
		},
		Entry("no right any more", userlimit.ErrForbidden, http.StatusForbidden, "refused"),
		Entry("a failed write", errors.New("write /secret/path"), http.StatusServiceUnavailable, "failed"),
	)

	It("records the refusal of a package with no identity", func() {
		auth.scope.Key = ""
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpUsersLimitSet, `{"max":5}`)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(store.calls).To(BeEmpty())
		Expect(audited).To(HaveLen(2))
	})

	It("answers unavailable where nothing keeps the limit", func() {
		f = newFixture(func(string, string) bool { return false })
		Expect(RegisterUserLimit(f.b, nil, nil)).To(Succeed())
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
		status, _ := call(OpUsersLimitStatus, `{}`)
		Expect(status).To(Equal(http.StatusServiceUnavailable))
	})
})
