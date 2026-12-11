// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// fakeRegistry keeps records the way the policy does: by ID, with an owner and
// the add-on, and answers a resource of somebody else like one that is not
// there.
type fakeRegistry struct {
	records map[string]fakeRecord
	err     error
}

type fakeRecord struct{ owner, addon, ref string }

func (f *fakeRegistry) Register(_ context.Context, actor contract.Actor, addonID, id, ref string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if r, ok := f.records[id]; ok {
		if r.owner != actor.UserID || r.addon != addonID || r.ref != ref {
			return false, ErrForbidden
		}
		return false, nil
	}
	f.records[id] = fakeRecord{actor.UserID, addonID, ref}
	return true, nil
}

func (f *fakeRegistry) Release(_ context.Context, actor contract.Actor, addonID, id, _ string) (bool, error) {
	r, ok := f.records[id]
	if !ok || r.owner != actor.UserID || r.addon != addonID {
		return false, nil
	}
	delete(f.records, id)
	return true, nil
}

var _ = Describe("Resource registration operations", func() {
	const addon = "notes"
	var (
		f       *delegatedFixture
		reg     *fakeRegistry
		audited []string
		audErr  error
	)
	BeforeEach(func() {
		f = newDelegatedFixture()
		reg, audited, audErr = &fakeRegistry{records: map[string]fakeRecord{}}, nil, nil
		Expect(RegisterResources(f.b, &ResourceHost{Registry: reg, Audit: func(op, addonID, target, _, outcome string) error {
			audited = append(audited, op+" "+addonID+" ["+target+"] "+outcome)
			return audErr
		}})).To(Succeed())
		// "other" has no resources. grant, the add-on that did not ask for them.
		auth := NewStaticAuthority(map[string][]string{addon: {"resources."}, "other": {"inbox."}})
		f.handlers[addon] = f.b.HandlerForRuntime(addon, "secret-"+addon, auth, 0, "")
		f.handlers["other"] = f.b.HandlerForRuntime("other", "secret-other", auth, 0, "")
	})
	call := func(addonID, opID, user, op, args string) (int, contract.HostResponse) {
		GinkgoHelper()
		f.live(addonID, opID, user)
		return f.call(addonID, opID, op, json.RawMessage(args))
	}
	register := func(opID, user, key string) (contract.RegisterResourceResult, int) {
		GinkgoHelper()
		args, _ := json.Marshal(contract.RegisterResourceRequest{Key: key})
		code, out := call(addon, opID, user, OpResourcesRegister, string(args))
		var r contract.RegisterResourceResult
		if code == http.StatusOK {
			Expect(json.Unmarshal(out.Result, &r)).To(Succeed())
		}
		return r, code
	}
	release := func(opID, user, id string) (bool, int) {
		GinkgoHelper()
		args, _ := json.Marshal(contract.ReleaseResourceRequest{ResourceID: id})
		code, out := call(addon, opID, user, OpResourcesRelease, string(args))
		var r contract.ReleaseResourceResult
		if code == http.StatusOK {
			Expect(json.Unmarshal(out.Result, &r)).To(Succeed())
		}
		return r.Released, code
	}

	It("gives one ID to one key, and says whether it was created", func() {
		a, code := register("r1", "ann", "notebook-1")
		Expect(code).To(Equal(http.StatusOK))
		Expect(a.Created).To(BeTrue())
		Expect(a.ResourceID).To(MatchRegexp(`^r[0-9a-f]{31}$`))
		b, _ := register("r2", "ann", "notebook-1")
		Expect(b.ResourceID).To(Equal(a.ResourceID))
		Expect(b.Created).To(BeFalse())
		c, _ := register("r3", "ann", "notebook-2")
		Expect(c.ResourceID).NotTo(Equal(a.ResourceID))
		Expect(c.Created).To(BeTrue())
		Expect(reg.records).To(HaveLen(2))
	})

	It("gives each person their own resource for the same key", func() {
		a, _ := register("r1", "ann", "notebook-1")
		b, _ := register("r2", "bob", "notebook-1")
		Expect(a.ResourceID).NotTo(Equal(b.ResourceID))
		Expect(reg.records[a.ResourceID].owner).To(Equal("ann"))
		Expect(reg.records[b.ResourceID].owner).To(Equal("bob"))
	})

	It("is refused without a live request of a person", func() {
		code, out := f.call(addon, "bg", OpResourcesRegister, map[string]any{"key": "k"})
		refusedWith(code, out, http.StatusForbidden, contract.HostNoLiveOperation)
		Expect(reg.records).To(BeEmpty())
	})

	DescribeTable("refuses a key that cannot be registered",
		func(args string) {
			code, out := call(addon, "bad", "ann", OpResourcesRegister, args)
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			Expect(reg.records).To(BeEmpty())
			Expect(audited).To(BeEmpty())
		},
		Entry("empty", `{"key":""}`),
		Entry("missing", `{}`),
		Entry("too long", `{"key":"`+strings.Repeat("k", contract.MaxRegisterKey+1)+`"}`),
		Entry("a control character", `{"key":"a\u0000b"}`),
		Entry("an unknown field", `{"key":"k","addonId":"other"}`),
	)

	It("accepts a key of the longest size", func() {
		_, code := register("r1", "ann", strings.Repeat("k", contract.MaxRegisterKey))
		Expect(code).To(Equal(http.StatusOK))
	})

	It("releases a resource of the person, and a second release finds none", func() {
		a, _ := register("r1", "ann", "notebook-1")
		ok, code := release("r2", "ann", a.ResourceID)
		Expect(code).To(Equal(http.StatusOK))
		Expect(ok).To(BeTrue())
		Expect(reg.records).To(BeEmpty())
		ok, code = release("r3", "ann", a.ResourceID)
		Expect(code).To(Equal(http.StatusOK))
		Expect(ok).To(BeFalse(), "not an error, so the add-on can retry")
	})

	It("does not release the resource of another person, and does not say it exists", func() {
		a, _ := register("r1", "ann", "notebook-1")
		ok, code := release("r2", "bob", a.ResourceID)
		Expect(code).To(Equal(http.StatusOK))
		Expect(ok).To(BeFalse())
		Expect(reg.records).To(HaveKey(a.ResourceID))
	})

	It("answers false for an ID it does not know and refuses text that is not an ID", func() {
		ok, code := release("r1", "ann", "r00000000000000000000000000000000")
		Expect(code).To(Equal(http.StatusOK))
		Expect(ok).To(BeFalse())
		_, code = release("r2", "ann", "x y")
		Expect(code).To(Equal(http.StatusBadRequest))
	})

	It("records the request and how it ended", func() {
		a, _ := register("r1", "ann", "notebook-1")
		Expect(audited).To(Equal([]string{
			"resources.register " + addon + " [" + a.ResourceID + "] requested",
			"resources.register " + addon + " [" + a.ResourceID + "] done",
		}))
		audited = nil
		_, _ = release("r2", "ann", a.ResourceID)
		Expect(audited).To(HaveLen(2))
		Expect(audited[0]).To(HavePrefix("resources.release " + addon))
	})

	It("changes nothing that cannot be recorded", func() {
		audErr = errors.New("disk full")
		_, code := register("r1", "ann", "notebook-1")
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(reg.records).To(BeEmpty())
	})

	It("shows a full quota as a refusal the add-on can read", func() {
		reg.err = Refusal("the person has the most resources this server allows")
		args, _ := json.Marshal(contract.RegisterResourceRequest{Key: "k"})
		code, out := call(addon, "q1", "ann", OpResourcesRegister, string(args))
		Expect(code).To(Equal(http.StatusConflict), "%+v", out)
		Expect(out.Error.Message).To(ContainSubstring("most resources"))
	})

	It("is denied to an add-on that did not ask for the operation", func() {
		f.live("other", "o1", "ann")
		code, out := f.call("other", "o1", OpResourcesRegister, map[string]any{"key": "k"})
		refusedWith(code, out, http.StatusForbidden, contract.HostUnknownOp)
		Expect(reg.records).To(BeEmpty())
	})

	It("is unavailable without a registry", func() {
		b := New(f.inflight, always, contract.DefaultLimits())
		Expect(RegisterResources(b, nil)).To(Succeed())
		h := b.HandlerForRuntime(addon, "secret-"+addon, NewStaticAuthority(map[string][]string{addon: {"resources."}}), 0, "")
		f.handlers[addon] = h
		args, _ := json.Marshal(contract.RegisterResourceRequest{Key: "k"})
		code, _ := call(addon, "u1", "ann", OpResourcesRegister, string(args))
		Expect(code).NotTo(Equal(http.StatusOK))
	})

	It("derives the ID from the person, the add-on and the key alone", func() {
		ann := contract.Actor{UserID: "ann", Mode: "named-user", CredentialID: "c1"}
		ann2 := contract.Actor{UserID: "ann", Mode: "named-user", CredentialID: "c2"}
		Expect(RegisteredResourceID(ann, "notes", "k")).To(Equal(RegisteredResourceID(ann2, "notes", "k")), "another key of the same person is the same person")
		Expect(RegisteredResourceID(ann, "notes", "k")).NotTo(Equal(RegisteredResourceID(ann, "other", "k")))
		Expect(RegisteredResourceID(ann, "notes", "k")).NotTo(Equal(RegisteredResourceID(contract.Actor{UserID: "ann", Mode: "local-owner"}, "notes", "k")))
	})

	It("is among the operations the host knows and describes", func() {
		for _, op := range []string{OpResourcesRegister, OpResourcesRelease} {
			Expect(SupportedOperations()).To(ContainElement(op))
			_, _, _, ok := DescribeOperation(op)
			Expect(ok).To(BeTrue(), op)
		}
	})

})
