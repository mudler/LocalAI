// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the reminder routes", func() {
	var (
		e           *echo.Echo
		records     reminders.Store
		consents    delegations.Store
		deps        ReminderDeps
		withdrawn   []reminders.Setting
		withdrawErr error
		consent     reminders.Consent
		tested      []string
		result      gateway.ReminderTestResult
		testErr     error
	)
	ctx := context.Background()
	owner := auth.AddonLocalOwnerID
	BeforeEach(func() {
		var err error
		records, err = reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		consents, err = delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		withdrawn, withdrawErr, tested, testErr = nil, nil, nil, nil
		consent, result = reminders.Consent{}, gateway.ReminderTestResult{}
		asks := func(_ context.Context, _ contract.Actor, id string) (DelegationAsks, bool, error) {
			switch id {
			case "notes":
				return DelegationAsks{Reminders: true}, true, nil
			case "quiet":
				return DelegationAsks{Ops: []string{contract.InboxPostOp}}, true, nil
			}
			return DelegationAsks{}, false, nil
		}
		bindings := func(context.Context, string) ([]DelegationBindingOption, error) {
			return []DelegationBindingOption{{ID: "mine", Kind: "telegram", Name: "Bot", Enabled: true, NotifyChat: true}}, nil
		}
		deps = ReminderDeps{
			Asks: asks,
			// The caller is a viewer of r1; r2 belongs to somebody else.
			Resources: func(context.Context, contract.Actor, string) (gateway.ResourceList, error) {
				return gateway.ResourceList{Resources: []gateway.ResourceInfo{{ID: "r1", Name: "Shopping", Role: "viewer"}}}, nil
			},
			Store:    records,
			Owner:    func(string) string { return owner },
			Consent:  func(context.Context, string, string) (reminders.Consent, error) { return consent, nil },
			Bindings: bindings,
			Withdraw: func(_ context.Context, s reminders.Setting) error {
				withdrawn = append(withdrawn, s)
				return withdrawErr
			},
			Test: func(_ context.Context, _ contract.Actor, addonID, resource string) (gateway.ReminderTestResult, error) {
				tested = append(tested, addonID+"/"+resource)
				return result, testErr
			},
		}
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e = echo.New()
		e.GET("/api/addons/:id/reminders/:resource", GetReminders(deps, nil, mode))
		e.PUT("/api/addons/:id/reminders/:resource", PutReminders(deps, nil, mode))
		e.POST("/api/addons/:id/reminders/:resource/test", TestReminders(deps, nil, mode))
		delegated := DelegationDeps{Asks: asks, Store: consents, Owner: deps.Owner, Bindings: bindings}
		e.GET("/api/addons/:id/delegation", GetDelegation(delegated, nil, mode))
		e.PUT("/api/addons/:id/delegation", PutDelegation(delegated, nil, mode))
	})
	do := func(method, path, id, body string, mod ...func(*http.Request)) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set(ConfirmHeader, id)
		for _, m := range mod {
			m(r)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
	view := func(body string) ReminderResponse {
		var out ReminderResponse
		Expect(json.Unmarshal([]byte(body), &out)).To(Succeed())
		return out
	}
	const path = "/api/addons/notes/reminders/r1"
	const save = `{"atTime":true,"leadMinutes":30,"summary":true,"summaryAt":"07:30","zone":"Europe/Rome","language":"it"}`

	It("lets a viewer read and save their own setting only", func() {
		Expect(records.PutSetting(ctx, reminders.Setting{User: "other", Addon: "notes", Resource: "r1", Saved: true, LeadMinutes: 5})).To(Succeed())
		code, body := do(http.MethodGet, path, "notes", "")
		Expect(code).To(Equal(200), body)
		Expect(body).To(MatchJSON(`{"saved":false,"dismissed":false,"atTime":true,"leadMinutes":0,"summary":false,"summaryAt":"08:00","inbox":false,"connections":[]}`))

		consent = reminders.Consent{Inbox: true, Chats: []string{"mine", "gone"}}
		code, body = do(http.MethodPut, path, "notes", save)
		Expect(code).To(Equal(200), body)
		Expect(body).To(MatchJSON(`{"saved":true,"dismissed":false,"atTime":true,"leadMinutes":30,"summary":true,"summaryAt":"07:30","inbox":true,"connections":[{"kind":"telegram","name":"Bot"}]}`))
		s, ok, err := records.Setting(ctx, owner, "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(s.ResourceName).To(Equal("Shopping"))
		Expect(s.Zone).To(Equal("Europe/Rome"))
		Expect(s.Language).To(Equal("it"))
		Expect(s.SavedAt).NotTo(BeZero())
		theirs, _, _ := records.Setting(ctx, "other", "notes", "r1")
		Expect(theirs.LeadMinutes).To(Equal(5))

		// No field names a person.
		code, _ = do(http.MethodPut, path, "notes", `{"user":"other","atTime":true,"zone":"UTC"}`)
		Expect(code).To(Equal(400))
	})

	It("answers 404 for a resource not shared with the caller, and for an add-on with no reminder source", func() {
		for _, p := range []string{"/api/addons/notes/reminders/r2", "/api/addons/quiet/reminders/r1", "/api/addons/nope/reminders/r1"} {
			id := strings.Split(p, "/")[3]
			for _, call := range [][2]string{{http.MethodGet, p}, {http.MethodPut, p}, {http.MethodPost, p + "/test"}} {
				code, body := do(call[0], call[1], id, save)
				Expect(code).To(Equal(404), call[0]+" "+call[1]+" "+body)
			}
		}
		Expect(tested).To(BeEmpty())
		all, err := records.Settings(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(BeEmpty())
	})

	It("refuses a write without the browser confirmation", func() {
		noConfirm := func(r *http.Request) { r.Header.Del(ConfirmHeader) }
		bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer k") }
		for _, mod := range []func(*http.Request){noConfirm, bearer} {
			for _, call := range [][2]string{{http.MethodPut, path}, {http.MethodPost, path + "/test"}} {
				code, body := do(call[0], call[1], "notes", save, mod)
				Expect(code).To(Equal(403), body)
				Expect(body).To(ContainSubstring("not_human_surface"))
			}
		}
		Expect(tested).To(BeEmpty())
		_, ok, _ := records.Setting(ctx, owner, "notes", "r1")
		Expect(ok).To(BeFalse())
	})

	It("refuses leadMinutes 10081, summaryAt 24:00 and an unknown zone", func() {
		for _, body := range []string{
			`{"leadMinutes":10081,"zone":"UTC"}`, `{"leadMinutes":-1,"zone":"UTC"}`,
			`{"summaryAt":"24:00","zone":"UTC"}`, `{"summaryAt":"8:00","zone":"UTC"}`,
			`{"zone":"Mars/Olympus"}`, `{"zone":"Local"}`, `{"atTime":true}`,
			`{"zone":"UTC","language":"not a language"}`,
			`{"dismissed":true,"atTime":true}`,
		} {
			code, out := do(http.MethodPut, path, "notes", body)
			Expect(code).To(Equal(400), body+" "+out)
		}
		_, ok, _ := records.Setting(ctx, owner, "notes", "r1")
		Expect(ok).To(BeFalse())
		code, out := do(http.MethodPut, path, "notes", `{"leadMinutes":10080,"summaryAt":"23:59","zone":"UTC"}`)
		Expect(code).To(Equal(200), out)
		code, out = do(http.MethodPut, path, "notes", `{"atTime":true,"zone":"UTC"}`)
		Expect(code).To(Equal(200), out)
		Expect(view(out).SummaryAt).To(Equal("08:00"))
	})

	It("takes the notices away when reminders are dismissed", func() {
		code, out := do(http.MethodPut, path, "notes", save)
		Expect(code).To(Equal(200), out)
		code, out = do(http.MethodPut, path, "notes", `{"dismissed":true}`)
		Expect(code).To(Equal(200), out)
		Expect(view(out).Saved).To(BeFalse())
		Expect(view(out).Dismissed).To(BeTrue())
		Expect(withdrawn).To(HaveLen(1))
		Expect(withdrawn[0].User).To(Equal(owner))
		Expect(withdrawn[0].Resource).To(Equal("r1"))
		all, err := records.Settings(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(BeEmpty())

		// A notice that could not be removed is not reported as removed.
		withdrawErr = errors.New("inbox down")
		code, _ = do(http.MethodPut, path, "notes", `{"dismissed":true}`)
		Expect(code).To(Equal(503))
	})

	It("offers inbox and connections for a reminder-source add-on with no delegated operation", func() {
		code, out := do(http.MethodGet, "/api/addons/notes/delegation", "notes", "")
		Expect(code).To(Equal(200), out)
		Expect(out).To(ContainSubstring(`"asks":[]`))
		Expect(out).To(ContainSubstring(`"id":"mine"`))
		code, out = do(http.MethodPut, "/api/addons/notes/delegation", "notes", `{"inbox":true,"connections":[{"binding":"mine"}]}`)
		Expect(code).To(Equal(200), out)
		d, ok, err := consents.Get(ctx, owner, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(d.InboxAllowed()).To(BeTrue())
		Expect(d.Connections()).To(HaveLen(1))
		// A single connection may also be named as the binding.
		code, out = do(http.MethodPut, "/api/addons/notes/delegation", "notes", `{"binding":"mine"}`)
		Expect(code).To(Equal(200), out)

		for _, body := range []string{`{"model":"m1"}`, `{"agent":"ag1"}`, `{"conversations":true}`, `{"toolCalls":true}`} {
			code, out = do(http.MethodPut, "/api/addons/notes/delegation", "notes", body)
			Expect(code).To(Equal(400), body+" "+out)
		}
	})

	It("test sends nowhere when nothing is allowed", func() {
		code, out := do(http.MethodPost, path+"/test", "notes", "")
		Expect(code).To(Equal(200), out)
		Expect(out).To(MatchJSON(`{"inbox":false,"connections":0}`))
		Expect(tested).To(Equal([]string{"notes/r1"}))
	})

	It("reports what the owner answers to a test", func() {
		result = gateway.ReminderTestResult{NotSaved: true}
		code, out := do(http.MethodPost, path+"/test", "notes", "")
		Expect(code).To(Equal(409), out)
		result = gateway.ReminderTestResult{RetryAfterSeconds: 90}
		code, out = do(http.MethodPost, path+"/test", "notes", "")
		Expect(code).To(Equal(429), out)
		result, testErr = gateway.ReminderTestResult{}, gateway.ErrUnavailable
		code, out = do(http.MethodPost, path+"/test", "notes", "")
		Expect(code).To(Equal(503), out)
	})
})
