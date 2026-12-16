// SPDX-License-Identifier: MIT
package studio

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a connector call whose add-on access cannot be checked", func() {
	It("answers 503, so a client retries and does not read a refusal", func() {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/chats/connectors/kinds", nil), rec)
		Expect(failConnector(c, fmt.Errorf("check: %w", gateway.ErrUnavailable))).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})

var _ = Describe("a trigger request whose add-on access cannot be checked", func() {
	It("answers 503", func() {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/chats/triggers/sources", nil), rec)
		Expect(failTrigger(c, fmt.Errorf("check: %w", gateway.ErrUnavailable))).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})

var _ = Describe("the access view of add-on tools", func() {
	It("carries what a turn of each kind of sender may run", func() {
		out := accessOut(studiosvc.AccessView{AddonToolsUnknown: true, AddonTools: []studiosvc.AddonToolHold{{
			Addon: "diary", Capability: contract.CapToolsWrite, Tools: []string{"entry-add"}, OwnData: true,
			Decisions: map[string]studiosvc.Decision{
				"anyone": {Capability: contract.CapToolsWrite, Allowed: true, Via: studiosvc.ViaOwnData},
				"listed": {Capability: contract.CapToolsWrite, Code: studiosvc.CodeSenderNeedsPairing},
			},
		}}}, "it")
		Expect(out.AddonToolsUnknown).To(BeTrue())
		Expect(out.AddonTools).To(HaveLen(1))
		h := out.AddonTools[0]
		Expect(h.OwnData).To(BeTrue())
		Expect(h.Decisions["anyone"].Allowed).To(BeTrue())
		Expect(h.Decisions["anyone"].Via).To(Equal("own-data"))
		Expect(h.Decisions["listed"].Allowed).To(BeFalse())
		// A refusal reads in the language of the page, like that of a subject.
		Expect(h.Decisions["listed"].LocalizedMessage).NotTo(BeEmpty())
	})
})

var _ = Describe("an access view that does not know an answer", func() {
	It("says so, and reads in the language of the page", func() {
		out := accessOut(studiosvc.AccessView{Subjects: []studiosvc.AccessSubjectView{{ID: "paired", Decisions: []studiosvc.Decision{
			{Capability: contract.CapToolsWrite, Unknown: true, Code: studiosvc.CodeOwnAccountsOnly, Message: "It depends on the person."},
		}}}}, "it")
		Expect(out.Subjects).To(HaveLen(1))
		d := out.Subjects[0].Decisions[0]
		Expect(d.Unknown).To(BeTrue())
		Expect(d.Allowed).To(BeFalse())
		Expect(d.LocalizedMessage).NotTo(BeEmpty())
	})
})
