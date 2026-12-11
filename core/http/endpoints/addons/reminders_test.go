// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
		ops         []string
		listErr     error
		gone        bool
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
		ops, listErr, gone = nil, nil, false
		asks := func(_ context.Context, _ contract.Actor, id string) (DelegationAsks, bool, error) {
			switch id {
			case "notes":
				return DelegationAsks{Ops: ops, Reminders: true}, !gone, nil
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
				return gateway.ResourceList{Resources: []gateway.ResourceInfo{{ID: "r1", Name: "Shopping", Role: "viewer"}}}, listErr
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
		Expect(all).To(ConsistOf(HaveField("Saved", false)))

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
		Expect(d.ForReminders().InboxAllowed()).To(BeTrue())
		Expect(d.ForReminders().Connections()).To(HaveLen(1))
		// A single connection may also be named as the binding.
		code, out = do(http.MethodPut, "/api/addons/notes/delegation", "notes", `{"binding":"mine"}`)
		Expect(code).To(Equal(200), out)

		for _, body := range []string{`{"model":"m1"}`, `{"agent":"ag1"}`, `{"conversations":true}`, `{"toolCalls":true}`} {
			code, out = do(http.MethodPut, "/api/addons/notes/delegation", "notes", body)
			Expect(code).To(Equal(400), body+" "+out)
		}
	})

	It("keeps consent to reminders away from operations the add-on asks for later, until saved again", func() {
		const delegation = "/api/addons/notes/delegation"
		const choice = `{"inbox":true,"connections":[{"binding":"mine"}]}`
		code, out := do(http.MethodPut, delegation, "notes", choice)
		Expect(code).To(Equal(200), out)
		stored := func() delegations.Delegation {
			d, ok, err := consents.Get(ctx, owner, "notes")
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			return d
		}
		// While it only reminds there is nothing a save would widen.
		Expect(out).NotTo(ContainSubstring(`RemindersOnly"`))
		// The next version asks to send.
		ops = []string{contract.ConnectorNotifyOp, contract.InboxPostOp}
		for range 2 {
			Expect(stored().InboxAllowed()).To(BeFalse())
			Expect(stored().Binding).To(BeEmpty())
			Expect(stored().Connections()).To(BeEmpty())
			// The person still reads what they chose.
			code, out = do(http.MethodGet, delegation, "notes", "")
			Expect(code).To(Equal(200), out)
			var view DelegationResponse
			Expect(json.Unmarshal([]byte(out), &view)).To(Succeed())
			Expect(view.Inbox).To(BeTrue())
			Expect(view.Binding).To(Equal("mine"))
			Expect(view.Connections).To(HaveLen(1))
			// And is told that saving it allows more than reminders.
			Expect(view.InboxRemindersOnly).To(BeTrue())
			Expect(view.ConnectionsRemindersOnly).To(BeTrue())
		}
		code, out = do(http.MethodPut, delegation, "notes", choice)
		Expect(code).To(Equal(200), out)
		Expect(out).NotTo(ContainSubstring(`RemindersOnly"`))
		Expect(stored().InboxAllowed()).To(BeTrue())
		Expect(stored().Binding).To(Equal("mine"))
		Expect(stored().ForReminders().Connections()).To(HaveLen(1))
	})

	DescribeTable("says for the inbox and for the connections apart which one is for reminders only",
		func(first, then string, inboxOnly, connectionsOnly bool) {
			const delegation = "/api/addons/notes/delegation"
			ops = []string{first}
			code, out := do(http.MethodPut, delegation, "notes", `{"inbox":true,"connections":[{"binding":"mine"}]}`)
			Expect(code).To(Equal(200), out)
			ops = []string{first, then}
			code, out = do(http.MethodGet, delegation, "notes", "")
			Expect(code).To(Equal(200), out)
			var view DelegationResponse
			Expect(json.Unmarshal([]byte(out), &view)).To(Succeed())
			Expect(view.Inbox).To(BeTrue())
			Expect(view.Connections).To(HaveLen(1))
			Expect(view.InboxRemindersOnly).To(Equal(inboxOnly))
			Expect(view.ConnectionsRemindersOnly).To(Equal(connectionsOnly))
		},
		Entry("a real inbox grant stays one when sending is added", contract.InboxPostOp, contract.ConnectorNotifyOp, false, true),
		Entry("a real connection stays one when inbox posts are added", contract.ConnectorActionsOp, contract.InboxPostOp, true, false),
	)

	It("lets a person turn reminders off when the resource or the add-on cannot be listed", func() {
		code, out := do(http.MethodPut, path, "notes", save)
		Expect(code).To(Equal(200), out)
		for _, broken := range []func(){
			func() { listErr = gateway.ErrUnavailable },
			func() { listErr = gateway.ErrForbidden },
			func() { gone = true },
		} {
			listErr, gone = nil, false
			broken()
			code, out = do(http.MethodPut, path, "notes", `{"zone":"UTC"}`)
			Expect(code).To(Equal(200), out)
			s, _, _ := records.Setting(ctx, owner, "notes", "r1")
			Expect(s.ResourceName).To(Equal("Shopping"))
			Expect(s.AtTime).To(BeFalse())
			code, out = do(http.MethodPut, path, "notes", `{"dismissed":true}`)
			Expect(code).To(Equal(200), out)
			Expect(view(out).Dismissed).To(BeTrue())
			// Turning them on still needs the resource.
			code, _ = do(http.MethodPut, path, "notes", save)
			Expect(code).NotTo(Equal(200))
		}
		// With no setting of their own there is nothing to turn off.
		gone, listErr = false, nil
		code, _ = do(http.MethodPut, "/api/addons/notes/reminders/r2", "notes", `{"dismissed":true}`)
		Expect(code).To(Equal(404))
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

var _ = Describe("a test reminder with accounts and one local owner", func() {
	It("names the signed-in person to the owner", func() {
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		records, err := reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		var asked []contract.Actor
		deps := ReminderDeps{
			Asks: func(context.Context, contract.Actor, string) (DelegationAsks, bool, error) {
				return DelegationAsks{Reminders: true}, true, nil
			},
			Resources: func(context.Context, contract.Actor, string) (gateway.ResourceList, error) {
				return gateway.ResourceList{Resources: []gateway.ResourceInfo{{ID: "r1"}}}, nil
			},
			Store: records,
			Owner: func(user string) string { return user },
			Test: func(_ context.Context, a contract.Actor, _, _ string) (gateway.ReminderTestResult, error) {
				asked = append(asked, a)
				return gateway.ReminderTestResult{}, nil
			},
		}
		e := echo.New()
		e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				c.Set("auth_user", &auth.User{ID: "ann"})
				c.Set("_auth_session", &auth.Session{ID: "s1"})
				return next(c)
			}
		})
		e.POST("/api/addons/:id/reminders/:resource/test", TestReminders(deps, db, WithOwnership(auth.AddonModeLocalOwner)))
		r := httptest.NewRequest(http.MethodPost, "/api/addons/notes/reminders/r1/test", nil)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set(ConfirmHeader, "notes")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		Expect(rec.Code).To(Equal(200), rec.Body.String())
		Expect(asked).To(Equal([]contract.Actor{{UserID: "ann", CredentialID: "session:s1", Mode: auth.AddonModeNamedUser}}))
	})
})
