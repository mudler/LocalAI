// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("inbox.post", func() {
	var (
		f       *delegatedFixture
		inbox   *notify.Service
		id      string
		allowed bool
	)
	ctx := context.Background()
	consent := func(user, addon string, opts ...delegations.SetOption) {
		_, err := f.store.SetAgents(ctx, user, addon, nil, time.Now(), opts...)
		Expect(err).NotTo(HaveOccurred())
	}
	BeforeEach(func() {
		f = newDelegatedFixture()
		st, err := notify.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		inbox = notify.NewService(notify.Options{Store: st})
		allowed = true
		f.host.Inbox = inbox
		f.host.MayUse = func(_ context.Context, _, _ string) error {
			if allowed {
				return nil
			}
			return errors.New("denied")
		}
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Order notes", Pages: []string{"runs", "settings"}}, addonID == "notes", nil
		}
		id = f.delegate("ann", "notes", "", "")
		consent("ann", "notes", delegations.AllowInbox())
	})
	post := func(args map[string]any) (int, contract.HostResponse) {
		if _, ok := args["delegation"]; !ok {
			args["delegation"] = id
		}
		return f.call("notes", "bg", contract.InboxPostOp, args)
	}
	outcome := func(args map[string]any) string {
		code, res := post(args)
		ExpectWithOffset(1, code).To(Equal(http.StatusOK), "%+v", res)
		var out contract.InboxPostResult
		ExpectWithOffset(1, json.Unmarshal(res.Result, &out)).To(Succeed())
		return out.Outcome
	}
	rows := func(user string) []notify.Notification {
		list, err := inbox.List(ctx, user, false, 0)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	refusedWith := func(code int, res contract.HostResponse, status int, kind string) {
		ExpectWithOffset(1, code).To(Equal(status), "%+v", res)
		ExpectWithOffset(1, res.Error).NotTo(BeNil())
		ExpectWithOffset(1, res.Error.Code).To(Equal(kind))
		ExpectWithOffset(1, rows("ann")).To(BeEmpty())
	}

	It("adds a row to the delegating person's inbox, named by the host", func() {
		Expect(outcome(map[string]any{"title": "Report ready", "body": "3 orders", "page": "runs/7?tab=log"})).To(Equal(contract.InboxCreated))
		got := rows("ann")
		Expect(got).To(HaveLen(1))
		Expect(got[0].Source).To(Equal(notify.SourceAddon))
		Expect(got[0].Origin).To(Equal("notes"))
		Expect(got[0].Params).To(HaveKeyWithValue("addon", "notes"))
		Expect(got[0].Params).To(HaveKeyWithValue("name", "Order notes"))
		Expect(got[0].Link).To(Equal("/app/addons/notes/runs/7?tab=log"))
		Expect(got[0].Kind).To(Equal(notify.KindRunEnded))
		Expect(rows("bob")).To(BeEmpty())
	})

	DescribeTable("maps the status to the kinds of the inbox",
		func(status, kind, state string) {
			outcome(map[string]any{"title": "x", "status": status})
			Expect(rows("ann")[0].Kind).To(Equal(kind))
			Expect(rows("ann")[0].Status).To(Equal(state))
		},
		Entry("ok", "ok", notify.KindRunEnded, notify.StatusOK),
		Entry("failed", "failed", notify.KindRunFailed, notify.StatusFailed),
		Entry("attention", "attention", notify.KindNeedsAttention, notify.StatusOK),
	)

	It("refuses without the agreement", func() {
		consent("ann", "notes")
		code, res := post(map[string]any{"title": "x"})
		refusedWith(code, res, http.StatusForbidden, "scope")
	})

	It("refuses once the delegation is gone", func() {
		Expect(f.store.Delete(ctx, "ann", "notes")).To(Succeed())
		code, res := post(map[string]any{"title": "x"})
		refusedWith(code, res, http.StatusForbidden, "scope")
	})

	It("refuses the delegation of another add-on", func() {
		other := f.delegate("ann", "other", "", "")
		consent("ann", "other", delegations.AllowInbox())
		code, res := post(map[string]any{"title": "x", "delegation": other})
		refusedWith(code, res, http.StatusForbidden, "scope")
	})

	It("refuses an owner who may no longer use the add-on", func() {
		allowed = false
		code, res := post(map[string]any{"title": "x"})
		refusedWith(code, res, http.StatusForbidden, "scope")
	})

	It("refuses an argument that names a person", func() {
		code, res := post(map[string]any{"title": "x", "userId": "bob"})
		refusedWith(code, res, http.StatusBadRequest, "bad_request")
	})

	DescribeTable("refuses a link outside the add-on's declared pages",
		func(page string) {
			code, res := post(map[string]any{"title": "x", "page": page})
			refusedWith(code, res, http.StatusBadRequest, "bad_request")
		},
		Entry("an external URL", "https://example.com"),
		Entry("a javascript URL", "javascript:alert(1)"),
		Entry("a traversal", "runs/../../other/runs"),
		Entry("a page it does not declare", "admin"),
		Entry("a page that only starts like one", "runsextra"),
		Entry("a link too long to store", "runs/"+strings.Repeat("a", 300)),
	)

	It("has no link for an add-on the host does not know", func() {
		f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) { return AddonFacts{}, false, nil }
		code, res := post(map[string]any{"title": "x"})
		refusedWith(code, res, http.StatusForbidden, "scope")
	})

	// during runs a call under a live request of a person.
	during := func(user string, level privacy.Level, args any) (int, contract.HostResponse) {
		e := env("notes", "page-"+user, "read", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = user
		DeferCleanup(f.inflight.BeginCall(privacy.WithLevel(context.Background(), level), e, ""))
		return f.call("notes", "page-"+user, contract.InboxPostOp, args)
	}

	It("uses the caller's own delegation during a request, and no other person's", func() {
		code, res := during("ann", privacy.Normal, map[string]any{"title": "x"})
		Expect(code).To(Equal(http.StatusOK), "%+v", res)
		Expect(rows("ann")).To(HaveLen(1))
		code, res = during("bob", privacy.Normal, map[string]any{"title": "x", "delegation": id})
		Expect(code).To(Equal(http.StatusForbidden), "%+v", res)
		Expect(rows("bob")).To(BeEmpty())
	})

	It("refuses a request of a person who delegated nothing", func() {
		code, res := during("cleo", privacy.Normal, map[string]any{"title": "x"})
		Expect(code).To(Equal(http.StatusForbidden), "%+v", res)
		Expect(rows("cleo")).To(BeEmpty())
	})

	It("stores nothing from an incognito conversation", func() {
		code, res := during("ann", privacy.ZeroRetention, map[string]any{"title": "secret"})
		refusedWith(code, res, http.StatusConflict, "conflict")
	})

	It("stores nothing from a job leased by an incognito call", func() {
		e := env("notes", "job-op", "read", time.Now().Add(time.Minute))
		e.Authority.Actor.UserID = "ann"
		end := f.inflight.BeginRuntimeChain(e, Binding{}, false, "inc", contract.EventChain{}, privacy.ZeroRetention)
		Expect(f.inflight.Lease("notes", "job-op", "inc", "job-abcdef", time.Now().Add(time.Minute))).To(Succeed())
		end()
		code, res := f.call("notes", "job-op", contract.InboxPostOp, map[string]any{"title": "secret", "delegation": id})
		refusedWith(code, res, http.StatusConflict, "conflict")
	})

	It("updates and withdraws its row by key", func() {
		Expect(outcome(map[string]any{"key": "job-1", "title": "Running", "status": "attention"})).To(Equal(contract.InboxCreated))
		first := rows("ann")[0]
		Expect(outcome(map[string]any{"key": "job-1", "title": "Running 2/3", "status": "attention"})).To(Equal(contract.InboxUpdated))
		Expect(rows("ann")).To(HaveLen(1))
		Expect(rows("ann")[0].ID).To(Equal(first.ID))
		Expect(outcome(map[string]any{"key": "job-1", "title": "Running 2/3", "status": "attention"})).To(Equal(contract.InboxUnchanged))
		Expect(outcome(map[string]any{"key": "job-1", "title": "Failed", "status": "failed"})).To(Equal(contract.InboxRenewed))
		Expect(rows("ann")).To(HaveLen(1))
		Expect(rows("ann")[0].ID).To(BeNumerically(">", first.ID))
		Expect(outcome(map[string]any{"key": "job-1", "withdraw": true})).To(Equal(contract.InboxWithdrawn))
		Expect(rows("ann")).To(BeEmpty())
		Expect(outcome(map[string]any{"key": "job-1", "withdraw": true})).To(Equal(contract.InboxUnchanged))
	})

	It("leaves a dismissed row dismissed unless it is announced again", func() {
		outcome(map[string]any{"key": "k", "title": "One"})
		Expect(inbox.Delete(ctx, "ann", []int64{rows("ann")[0].ID})).To(Succeed())
		outcome(map[string]any{"key": "k", "title": "Two"})
		Expect(rows("ann")).To(BeEmpty())
		Expect(outcome(map[string]any{"key": "k", "title": "Three", "announce": true})).To(Equal(contract.InboxRenewed))
		Expect(rows("ann")).To(HaveLen(1))
	})

	It("cannot touch the rows of an earlier delegation", func() {
		outcome(map[string]any{"key": "k", "title": "Old"})
		Expect(f.store.Delete(ctx, "ann", "notes")).To(Succeed())
		id = f.delegate("ann", "notes", "", "")
		consent("ann", "notes", delegations.AllowInbox())
		Expect(outcome(map[string]any{"key": "k", "withdraw": true})).To(Equal(contract.InboxUnchanged))
		Expect(rows("ann")).To(HaveLen(1))
	})

	It("limits the posts of an hour, and still lets the add-on withdraw", func() {
		for range InboxPostsPerHour {
			outcome(map[string]any{"key": "k", "title": "x"})
		}
		code, res := post(map[string]any{"title": "x"})
		Expect(code).To(Equal(http.StatusConflict), "%+v", res)
		Expect(outcome(map[string]any{"key": "k", "withdraw": true})).To(Equal(contract.InboxWithdrawn))
	})

	It("refuses on a server that has no inbox", func() {
		f.host.Inbox = nil
		code, res := post(map[string]any{"title": "x"})
		Expect(code).To(Equal(http.StatusConflict), "%+v", res)
	})
})
