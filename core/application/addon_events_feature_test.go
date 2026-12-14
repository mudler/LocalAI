// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the features events.emit asks of a person", func() {
	It("takes a report with add-ons alone, and keeps automations for chats", func() {
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).ToNot(HaveOccurred())
		mk := func(id string, perms auth.PermissionMap) {
			Expect(db.Create(&auth.User{ID: id, Email: id + "@example.com", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
			Expect(auth.UpdateUserPermissions(db, id, perms)).To(Succeed())
		}
		mk("chatter", auth.PermissionMap{auth.FeatureAddons: true, auth.FeatureChats: true})
		mk("quiet", auth.PermissionMap{auth.FeatureAddons: true, auth.FeatureChats: false})
		mk("none", auth.PermissionMap{auth.FeatureAddons: false, auth.FeatureChats: true})

		triggers := &fakeEventTriggers{}
		// The host as the server registers it, with only the add-ons and the
		// triggers replaced: its feature gate is the one under test.
		a := &Application{authDB: db, applicationConfig: config.NewApplicationConfig()}
		h := a.addonEventHost()
		h.addons = func() eventAddons { return &fakeEventAddons{} }
		h.triggers = func() eventTriggers { return triggers }
		in := hostops.NewInFlight()
		b := hostops.New(in, addonFeatureCheck(db), contract.DefaultLimits())
		Expect(hostops.RegisterEvents(b, h)).To(Succeed())

		serve := func(user string) int {
			end := in.Begin(contract.Envelope{
				Request:   contract.Request{AddonID: "notes", OperationID: "op-" + user, Generation: 1, Action: "read", Arguments: json.RawMessage(`{}`)},
				Authority: contract.Authority{Actor: contract.Actor{UserID: user, CredentialID: "c1", Mode: "named-user"}, Scope: "read", ExpiresAt: time.Now().Add(time.Minute)},
			})
			defer end()
			body, _ := json.Marshal(contract.HostRequest{OperationID: "op-" + user, Op: contract.EventsEmitOp,
				Arguments: json.RawMessage(`{"type":"notes.note.created","payload":{"id":"7"}}`)})
			req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
			req.Header.Set(contract.HostCredentialHeader, "secret")
			rec := httptest.NewRecorder()
			b.Handler("notes", "secret", []string{"events."}).ServeHTTP(rec, req)
			return rec.Code
		}

		Expect(serve("none")).To(Equal(http.StatusForbidden))
		Expect(serve("quiet")).To(Equal(http.StatusOK))
		Expect(triggers.levels).To(BeEmpty())
		Expect(serve("chatter")).To(Equal(http.StatusOK))
		Expect(triggers.levels).To(HaveLen(1))
		h.runs.stop()
	})
})
