//go:build auth

package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// legacyOwnerID is the account that LOCALAI_AUTH_LEGACY_OWNER names in the
// server below. It keeps the root storage area of the collections.
const legacyOwnerID = "55555555-5555-4555-8555-555555555555"

// newLegacyOwnerShareServer starts the server with a legacy owner, an admin
// that keeps the root storage area, and the accounts alice and bob, and
// returns a call as one of them from their browser session.
func newLegacyOwnerShareServer() (*application.Application, func(user, method, path, body, confirm string) (int, string)) {
	app, s := newAuthModesServer("named-user",
		config.WithAuthEnabled(true), config.WithAuthDatabaseURL(":memory:"), config.WithAuthAPIKeyHMACSecret(authModesHMACSecret),
		config.WithAuthLegacyOwnerEmail("owner@example.test"), config.WithDataPath(GinkgoT().TempDir()))
	db := app.AuthDB()
	sessions := map[string]string{}
	accounts := map[string]*auth.User{
		"owner": {ID: legacyOwnerID, Email: "owner@example.test", Name: "owner", Role: auth.RoleAdmin},
		"alice": {ID: shareRouteUsers["alice"], Email: "alice@example.test", Name: "alice", Role: auth.RoleUser},
		"bob":   {ID: shareRouteUsers["bob"], Email: "bob@example.test", Name: "bob", Role: auth.RoleUser},
		"admin": {ID: "66666666-6666-4666-8666-666666666666", Email: "admin@example.test", Name: "admin", Role: auth.RoleAdmin},
	}
	for name, u := range accounts {
		u.Status, u.Provider = auth.StatusActive, auth.ProviderLocal
		Expect(db.Create(u).Error).To(Succeed())
		Expect(auth.UpdateUserPermissions(db, u.ID, auth.PermissionMap{auth.FeatureCollections: true})).To(Succeed())
		session, err := auth.CreateSession(db, u.ID, authModesHMACSecret)
		Expect(err).NotTo(HaveOccurred())
		sessions[name] = session
	}
	return app, func(user, method, path, body, confirm string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "session", Value: sessions[user]})
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		if confirm != "" {
			req.Header.Set("X-LocalAI-Confirm", confirm)
		}
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
}

// collectionList is the part of GET /api/collections the tests read.
type collectionList struct {
	Collections []string `json:"collections"`
	Sharing     bool     `json:"sharing"`
	Shared      []struct {
		Name  string `json:"name"`
		Owner string `json:"owner"`
		Role  string `json:"role"`
	} `json:"shared"`
	Shares map[string]struct {
		ResourceID string `json:"resource_id"`
		SharedWith int    `json:"shared_with"`
	} `json:"shares"`
}

// The legacy owner shares the collections of the root storage area over the
// real routes, like any account shares its own.
var _ = Describe("Collections of the legacy owner over the real routes", func() {
	var (
		app  *application.Application
		call func(user, method, path, body, confirm string) (int, string)
	)
	BeforeEach(func() {
		if goruntime.GOOS != "linux" {
			Skip("the add-on runtime exists on Linux only")
		}
		app, call = newLegacyOwnerShareServer()
		app.StartCollections()
	})

	list := func(user string) collectionList {
		code, body := call(user, http.MethodGet, "/api/collections", "", "")
		Expect(code).To(Equal(http.StatusOK), body)
		var l collectionList
		Expect(json.Unmarshal([]byte(body), &l)).To(Succeed())
		return l
	}

	It("offers sharing to the legacy owner, shares a root collection and lets a viewer read it", func() {
		code, body := call("owner", http.MethodPost, "/api/collections", `{"name":"handbook"}`, "")
		Expect(code).To(Equal(http.StatusCreated), body)
		root, err := app.CollectionsService().ListForUser("")
		Expect(err).NotTo(HaveOccurred())
		Expect(root).To(ContainElement("handbook"), "the legacy owner's collection lives in the root area")

		l := list("owner")
		Expect(l.Collections).To(ContainElement("handbook"))
		Expect(l.Sharing).To(BeTrue(), "the Share action is offered to the legacy owner")
		code, body = call("owner", http.MethodGet, "/api/collections/handbook/entries", "", "")
		Expect(code).To(Equal(http.StatusOK), "the owner reads its root collection by name: %s", body)

		code, body = call("owner", http.MethodPost, "/api/collections/handbook/share", "", "")
		Expect(code).To(Equal(http.StatusOK), body)
		var share struct {
			ResourceID string `json:"resource_id"`
		}
		Expect(json.Unmarshal([]byte(body), &share)).To(Succeed())
		Expect(share.ResourceID).NotTo(BeEmpty())
		grant := "/api/shares/collection/" + share.ResourceID + "/grants/" + shareRouteUsers["bob"]
		code, body = call("owner", http.MethodPut, grant, `{"role":"viewer"}`, share.ResourceID)
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(list("owner").Shares).To(HaveKeyWithValue("handbook", HaveField("SharedWith", 1)))

		l = list("bob")
		Expect(l.Collections).To(BeEmpty())
		Expect(l.Shared).To(HaveLen(1))
		Expect(l.Shared[0].Name).To(Equal("handbook"))
		Expect(l.Shared[0].Owner).To(Equal("owner"))
		Expect(l.Shared[0].Role).To(Equal("viewer"))
		code, body = call("bob", http.MethodGet, "/api/collections/handbook/entries", "", "")
		Expect(code).To(Equal(http.StatusOK), "the viewer reads the root collection: %s", body)
		code, _ = call("bob", http.MethodPost, "/api/collections/handbook/reset", "", "")
		Expect(code).NotTo(Equal(http.StatusOK), "a reset stays the owner's")

		code, body = call("owner", http.MethodDelete, "/api/collections/handbook", "", "")
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(list("bob").Shared).To(BeEmpty(), "the grant went with the collection")
	})

	It("keeps a normal account in its own area, with sharing as before", func() {
		code, body := call("alice", http.MethodPost, "/api/collections", `{"name":"manuals"}`, "")
		Expect(code).To(Equal(http.StatusCreated), body)
		mine, err := app.CollectionsService().ListForUser(shareRouteUsers["alice"])
		Expect(err).NotTo(HaveOccurred())
		Expect(mine).To(ContainElement("manuals"))
		l := list("alice")
		Expect(l.Collections).To(Equal([]string{"manuals"}))
		Expect(l.Sharing).To(BeTrue())
		code, body = call("alice", http.MethodPost, "/api/collections/manuals/share", "", "")
		Expect(code).To(Equal(http.StatusOK), body)

		code, _ = call("owner", http.MethodPost, "/api/collections", `{"name":"handbook"}`, "")
		Expect(code).To(Equal(http.StatusCreated))
		code, _ = call("alice", http.MethodPost, "/api/collections/handbook/share", "", "")
		Expect(code).To(Equal(http.StatusNotFound), "the root collection is not alice's")
		code, _ = call("alice", http.MethodGet, "/api/collections/handbook/entries", "", "")
		Expect(code).To(Equal(http.StatusNotFound))
	})

	It("shows an administrator who views the legacy owner the root area", func() {
		view := "?user_id=" + legacyOwnerID
		code, body := call("admin", http.MethodPost, "/api/collections"+view, `{"name":"handbook"}`, "")
		Expect(code).To(Equal(http.StatusCreated), body)
		root, err := app.CollectionsService().ListForUser("")
		Expect(err).NotTo(HaveOccurred())
		Expect(root).To(ContainElement("handbook"), "it is made where the owner keeps its collections")

		code, body = call("admin", http.MethodGet, "/api/collections"+view, "", "")
		Expect(code).To(Equal(http.StatusOK), body)
		var l collectionList
		Expect(json.Unmarshal([]byte(body), &l)).To(Succeed())
		Expect(l.Collections).To(ContainElement("handbook"))
		code, body = call("admin", http.MethodGet, "/api/collections/handbook/entries"+view, "", "")
		Expect(code).To(Equal(http.StatusOK), body)
	})
})
