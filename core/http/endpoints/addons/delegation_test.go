// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the delegation routes", func() {
	var (
		store delegations.Store
		e     *echo.Echo
		deps  DelegationDeps
	)
	owner := auth.AddonLocalOwnerID
	build := func() {
		e = echo.New()
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e.GET("/api/addons/:id/delegation", GetDelegation(deps, nil, mode))
		e.PUT("/api/addons/:id/delegation", PutDelegation(deps, nil, mode))
		e.DELETE("/api/addons/:id/delegation", DeleteDelegation(deps, nil, mode))
	}
	BeforeEach(func() {
		s, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		store = s
		deps = DelegationDeps{
			Asks: func(_ context.Context, _ contract.Actor, id string) ([]string, bool, error) {
				switch id {
				case "notes":
					return []string{contract.ConnectorNotifyOp, contract.ConnectorActionsOp, contract.ModelChatOp}, true, nil
				case "quiet":
					return nil, true, nil
				case "chatonly":
					return []string{contract.ModelChatOp}, true, nil
				}
				return nil, false, nil
			},
			Store: store,
			Owner: func(string) string { return owner },
			Bindings: func(_ context.Context, o string) ([]DelegationBindingOption, error) {
				if o != owner {
					return nil, nil
				}
				return []DelegationBindingOption{{ID: "mine", Kind: "telegram", Name: "Bot", Enabled: true, NotifyChat: true, Buttons: true}}, nil
			},
			ModelAllowed: func(_ context.Context, _, m string) bool { return m == "m1" },
		}
		build()
	})
	req := func(method, id, body string, mod ...func(*http.Request)) (int, DelegationResponse, string) {
		r := httptest.NewRequest(method, "/api/addons/"+id+"/delegation", strings.NewReader(body))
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
		var out DelegationResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}

	It("shows what the add-on asks for and the caller's connections, with nothing chosen", func() {
		code, out, _ := req(http.MethodGet, "notes", "")
		Expect(code).To(Equal(200))
		Expect(out.Asks).To(ContainElement(contract.ConnectorNotifyOp))
		Expect(out.Delegation).To(BeEmpty())
		Expect(out.Bindings).To(HaveLen(1))
		Expect(out.Bindings[0].Buttons).To(BeTrue())
	})

	It("stores a choice, keeps its ID across changes, and clears it", func() {
		code, out, body := req(http.MethodPut, "notes", `{"binding":"mine","model":"m1"}`)
		Expect(code).To(Equal(200), body)
		Expect(contract.ValidDelegationID(out.Delegation)).To(BeTrue())
		id := out.Delegation
		Expect(out.Binding).To(Equal("mine"))
		Expect(out.Model).To(Equal("m1"))

		_, out, _ = req(http.MethodPut, "notes", `{"binding":"mine"}`)
		Expect(out.Delegation).To(Equal(id))
		Expect(out.Model).To(BeEmpty())

		code, out, _ = req(http.MethodDelete, "notes", "")
		Expect(code).To(Equal(200))
		Expect(out.Delegation).To(BeEmpty())
		_, found, _ := store.Get(context.Background(), owner, "notes")
		Expect(found).To(BeFalse())
	})

	DescribeTable("refuses a choice that is not the caller's to give, and stores nothing",
		func(id, body string) {
			code, _, b := req(http.MethodPut, id, body)
			Expect(code).To(Equal(400), b)
			_, found, _ := store.Get(context.Background(), owner, id)
			Expect(found).To(BeFalse())
		},
		Entry("another person's or a missing connection", "notes", `{"binding":"theirs"}`),
		Entry("a model the caller may not use", "notes", `{"model":"m2"}`),
		Entry("a connection to an add-on that asks for none", "chatonly", `{"binding":"mine"}`),
		Entry("an extra field", "notes", `{"binding":"mine","owner":"bob"}`),
		Entry("not JSON", "notes", `mine`),
	)

	It("answers 404 for an add-on that asks for nothing or is not there", func() {
		for _, id := range []string{"quiet", "nothing", "Bad..Name"} {
			code, _, _ := req(http.MethodGet, id, "")
			Expect(code).To(Equal(404), id)
			code, _, _ = req(http.MethodPut, id, `{"model":"m1"}`)
			Expect(code).To(Equal(404), id)
		}
	})

	DescribeTable("takes a change only from the person's own browser session",
		func(method string, mod func(*http.Request)) {
			_, err := store.Put(context.Background(), owner, "notes", "mine", "", timeNow())
			Expect(err).NotTo(HaveOccurred())
			code, _, body := req(method, "notes", `{"model":"m1"}`, mod)
			Expect(code).To(Equal(403), body)
			Expect(body).To(ContainSubstring("not_human_surface"))
			d, found, _ := store.Get(context.Background(), owner, "notes")
			Expect(found).To(BeTrue())
			Expect(d.Model).To(BeEmpty())
		},
		Entry("an API key on a write", http.MethodPut, func(r *http.Request) { r.Header.Set("Authorization", "Bearer sk-x") }),
		Entry("no confirmation on a write", http.MethodPut, func(r *http.Request) { r.Header.Del(ConfirmHeader) }),
		Entry("the confirmation of another add-on", http.MethodPut, func(r *http.Request) { r.Header.Set(ConfirmHeader, "other") }),
		Entry("a tool call", http.MethodPut, func(r *http.Request) { r.Header.Set("X-LocalAI-Tool-Call", "1") }),
		Entry("an API key on a delete", http.MethodDelete, func(r *http.Request) { r.Header.Set("Authorization", "Bearer sk-x") }),
		Entry("a cross-site delete", http.MethodDelete, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }),
	)

	It("answers 503 when the owner cannot say what the add-on asks for", func() {
		deps.Asks = func(context.Context, contract.Actor, string) ([]string, bool, error) {
			return nil, false, errors.New("down")
		}
		build()
		code, _, _ := req(http.MethodGet, "notes", "")
		Expect(code).To(Equal(503))
	})
})

func timeNow() time.Time { return time.Now() }
