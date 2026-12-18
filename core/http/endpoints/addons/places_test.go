// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakePlaces is the connector service of one person, who has the connection
// "mine". Anything else is not theirs.
type fakePlaces struct {
	store    delegations.Store
	bindings []studio.AddonBinding
	places   []studio.Place
	query    studio.PlaceQuery
	listed   int
	test     studio.PlaceTest
	tested   []studio.PlaceChoice
}

func (f *fakePlaces) Places(_ context.Context, _ string, q studio.PlaceQuery) ([]studio.Place, []studio.PlaceIssue, error) {
	f.query = q
	f.listed++
	return f.places, []studio.PlaceIssue{{Binding: "mine", Reason: studio.DestinationMissingScope, Scope: "channels:read"}}, nil
}

func (f *fakePlaces) OwnerAddonBindings(context.Context, string) ([]studio.AddonBinding, error) {
	return f.bindings, nil
}

func (f *fakePlaces) owned(in studio.PlaceChoice) (string, string, error) {
	if in.PlaceID == studio.PlaceIDOf("mine", "C1") {
		return "mine", "C1", nil
	}
	return "", "", connectors.ErrNotFound
}

func (f *fakePlaces) GrantPlace(ctx context.Context, owner, addonID string, in studio.PlaceChoice) (delegations.Delegation, string, error) {
	binding, chat, err := delegations.InboxPlace, delegations.InboxPlace, error(nil)
	if in.PlaceID != studio.PlaceInboxID {
		binding, chat, err = f.owned(in)
	}
	if err != nil {
		return delegations.Delegation{}, "", err
	}
	if in.Answer == "nobody" {
		return delegations.Delegation{}, "", connectors.ErrInvalid
	}
	d, err := f.store.ChangePlaces(ctx, owner, addonID, time.Now(), func(list []delegations.Connection) ([]delegations.Connection, error) {
		return append(list, delegations.Connection{Binding: binding, Places: []delegations.GrantedPlace{{Chat: chat, Answer: in.Answer, Receives: in.Receives}}}), nil
	})
	return d, studio.PlaceIDOf(binding, chat), err
}

func (f *fakePlaces) RemovePlace(ctx context.Context, owner, addonID, placeID string) error {
	_, err := f.store.ChangePlaces(ctx, owner, addonID, time.Now(), func(list []delegations.Connection) ([]delegations.Connection, error) {
		var out []delegations.Connection
		for _, c := range list {
			if studio.PlaceIDOf(c.Binding, c.Places[0].Chat) != placeID {
				out = append(out, c)
			}
		}
		return out, nil
	})
	return err
}

func (f *fakePlaces) TestPlace(_ context.Context, _, _ string, in studio.PlaceChoice) (studio.PlaceTest, error) {
	if _, _, err := f.owned(in); err != nil {
		return studio.PlaceTest{}, err
	}
	f.tested = append(f.tested, in)
	return f.test, nil
}

var _ = Describe("the place routes", func() {
	var (
		ctx       = context.Background()
		store     delegations.Store
		fake      *fakePlaces
		e         *echo.Echo
		inbox     []string
		mayUse    bool
		owner     = auth.AddonLocalOwnerID
		c1        = studio.PlaceIDOf("mine", "C1")
		pairedAgo = 85 * 24 * time.Hour
	)
	BeforeEach(func() {
		s, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		store, inbox, mayUse = s, nil, true
		fake = &fakePlaces{store: s, test: studio.PlaceTest{Delivery: delegations.Delivery{OK: true}},
			places: []studio.Place{
				{ID: c1, Binding: "mine", Chat: "C1", Name: "ops", Type: studio.PlaceChannel, State: studio.PlaceOK, Unverified: true, Suggested: true},
				{ID: studio.PlaceInboxID, Name: "LocalAI notifications", Type: studio.PlaceInbox, State: studio.PlaceOK},
			},
			bindings: []studio.AddonBinding{{Available: true, Buttons: true, Binding: connectors.Binding{ID: "mine", Kind: "slack", Name: "Bot", Enabled: true,
				Paired: []connectors.PairedSender{{SenderID: "U1", Me: true, At: time.Now().Add(-pairedAgo)}}}}},
		}
		deps := PlaceDeps{
			Asks: func(_ context.Context, _ contract.Actor, id string) (DelegationAsks, bool, error) {
				switch id {
				case "notes":
					return DelegationAsks{Ops: []string{contract.ConnectorNotifyOp}}, true, nil
				case "chatonly":
					return DelegationAsks{Ops: []string{contract.ModelChatOp}}, true, nil
				}
				return DelegationAsks{}, false, nil
			},
			Store:      store,
			Owner:      func(string) string { return owner },
			Places:     func() PlaceService { return fake },
			MayConnect: func(context.Context, string) bool { return mayUse },
			Inbox: func(_ context.Context, _, addon, title string) error {
				inbox = append(inbox, addon+": "+title)
				return nil
			},
		}
		e = echo.New()
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e.GET("/api/addons/:id/places", GetPlaces(deps, nil, mode))
		e.PUT("/api/addons/:id/places", PutPlace(deps, nil, mode))
		e.DELETE("/api/addons/:id/places/:destination", DeletePlace(deps, nil, mode))
		e.POST("/api/addons/:id/places/test", TestPlace(deps, nil, mode))
		e.DELETE("/api/addons/:id/places/channels", DeleteSavedChannel(deps, nil, mode))
		e.GET("/api/addons/:id/delegation", GetDelegation(deps.delegation(), nil, mode))
	})
	req := func(method, path, body string, mod ...func(*http.Request)) (int, string, http.Header) {
		r := httptest.NewRequest(method, "/api/addons/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		id, _, _ := strings.Cut(path, "/")
		id, _, _ = strings.Cut(id, "?")
		r.Header.Set(ConfirmHeader, id)
		for _, m := range mod {
			m(r)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String(), rec.Header()
	}
	view := func(body string) PlacesResponse {
		var v PlacesResponse
		Expect(json.Unmarshal([]byte(body), &v)).To(Succeed(), body)
		return v
	}

	It("lists places, issues, connections and no grant, without chat IDs", func() {
		code, body, _ := req(http.MethodGet, "notes/places?resource=r1&purpose=a&purpose=b&refresh=true", "")
		Expect(code).To(Equal(200), body)
		Expect(fake.query).To(Equal(studio.PlaceQuery{AddonID: "notes", ResourceID: "r1", Purposes: []string{"a", "b"}, Refresh: true}))
		v := view(body)
		Expect(v.Places).To(HaveLen(2))
		Expect(v.Places[0].Binding).To(Equal("mine"))
		Expect(v.Places[0].Granted).To(BeFalse())
		Expect(v.Issues).To(Equal([]PlaceIssueView{{Binding: "mine", Reason: "missing_scope", Scope: "channels:read"}}))
		Expect(v.Bindings).To(HaveLen(1))
		Expect(v.Bindings[0].Verification.State).To(Equal("expiring"))
		Expect(v.Bindings[0].Verification.ExpiresAt).NotTo(BeNil())
		Expect(v.Grants).To(BeEmpty())
		Expect(body).NotTo(ContainSubstring(`"C1"`))
	})

	It("keeps that the person added a place, and not for one the add-on asked for", func() {
		code, body, _ := req(http.MethodPut, "notes/places", `{"place":"`+c1+`","receives":true}`)
		Expect(code).To(Equal(200), body)
		Expect(view(body).Grants[0].Receives).To(BeTrue())
		code, body, _ = req(http.MethodPut, "notes/places", `{"place":"inbox"}`)
		Expect(code).To(Equal(200), body)
		Expect(view(body).Grants[1].Receives).To(BeFalse())
	})

	It("names the place of a channel saved before places existed", func() {
		_, err := store.Put(ctx, owner, "notes", "mine", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = store.SetAgents(ctx, owner, "notes", nil, time.Now(), delegations.WithConnections([]delegations.Connection{{Binding: "mine", Channels: []string{"C1", "C2"}}}))
		Expect(err).NotTo(HaveOccurred())
		_, body, _ := req(http.MethodGet, "notes/places", "")
		Expect(view(body).Channels).To(Equal([]SavedChannelView{
			{Binding: "mine", Channel: "C1", Place: c1},
			{Binding: "mine", Channel: "C2", Place: studio.PlaceIDOf("mine", "C2")},
		}))
		Expect(view(body).Grants).To(BeEmpty())
	})

	It("removes a saved channel at once, only for the person, and keeps the rest", func() {
		_, err := store.Put(ctx, owner, "notes", "mine", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = store.SetAgents(ctx, owner, "notes", nil, time.Now(), delegations.WithConnections([]delegations.Connection{{Binding: "mine", Channels: []string{"C1", "C2"}}}), delegations.AllowInbox())
		Expect(err).NotTo(HaveOccurred())
		code, _, _ := req(http.MethodDelete, "notes/places/channels?binding=mine&channel=C2", "", func(r *http.Request) { r.Header.Del(ConfirmHeader) })
		Expect(code).To(Equal(403))
		code, body, _ := req(http.MethodDelete, "notes/places/channels?binding=mine&channel=C2", "")
		Expect(code).To(Equal(200), body)
		Expect(view(body).Channels).To(Equal([]SavedChannelView{{Binding: "mine", Channel: "C1", Place: c1}}))
		d, _, err := store.Get(ctx, owner, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.InboxAllowed()).To(BeTrue())
		Expect(d.Binding).To(Equal("mine"))
	})

	It("says which destinations are granted places in the delegation, so an undo can see them", func() {
		_, body, _ := req(http.MethodPut, "notes/places", `{"place":"`+c1+`"}`)
		destination := view(body).Saved.DestinationID
		code, body, _ := req(http.MethodGet, "notes/delegation", "")
		Expect(code).To(Equal(200), body)
		var out DelegationResponse
		Expect(json.Unmarshal([]byte(body), &out)).To(Succeed())
		Expect(out.Places).To(Equal([]string{destination}))
	})

	It("counts the verified people of a connection", func() {
		fake.bindings[0].Binding.Paired = append(fake.bindings[0].Binding.Paired,
			connectors.PairedSender{SenderID: "U2", At: time.Now()},
			connectors.PairedSender{SenderID: "U3", At: time.Now().Add(-2 * connectors.PairedTTL)})
		_, body, _ := req(http.MethodGet, "notes/places", "")
		Expect(view(body).Bindings[0].Verified).To(Equal(2))
	})

	It("grants a place and returns what an add-on sends with, then shows its last delivery and removes it", func() {
		code, body, _ := req(http.MethodPut, "notes/places", `{"place":"`+c1+`","answer":"everyone"}`)
		Expect(code).To(Equal(200), body)
		v := view(body)
		d, _, err := store.Get(ctx, owner, "notes")
		Expect(err).NotTo(HaveOccurred())
		connection, destination := d.PlaceSelectors("mine", d.Places()[0].Places[0])
		Expect(v.Saved).To(Equal(&SavedPlace{Place: c1, ConnectionID: connection, DestinationID: destination}))
		Expect(v.Delegation).To(Equal(d.ID))
		Expect(v.Places[0].Granted).To(BeTrue())
		Expect(v.Grants).To(HaveLen(1))
		g := v.Grants[0]
		Expect(g.Name).To(Equal("ops"))
		Expect(g.Answer).To(Equal("everyone"))
		Expect(g.State).To(Equal("ok"))
		Expect(g.DestinationID).To(Equal(destination))
		Expect(g.LastDelivery).To(BeNil())

		Expect(store.RecordDelivery(ctx, owner, "notes", destination, delegations.Delivery{At: time.Now(), Reason: "is_archived", Error: "archived"})).To(Succeed())
		_, body, _ = req(http.MethodGet, "notes/places", "")
		last := view(body).Grants[0].LastDelivery
		Expect(last.OK).To(BeFalse())
		Expect(last.Reason).To(Equal("is_archived"))

		fake.bindings = nil
		_, body, _ = req(http.MethodGet, "notes/places", "")
		Expect(view(body).Grants[0].State).To(Equal("unavailable"))
		Expect(view(body).Grants[0].Reason).To(Equal("removed"))

		code, body, _ = req(http.MethodDelete, "notes/places/"+destination, "")
		Expect(code).To(Equal(200), body)
		Expect(view(body).Grants).To(BeEmpty())
		code, body, _ = req(http.MethodDelete, "notes/places/"+destination, "")
		Expect(code).To(Equal(200), body)
	})

	DescribeTable("refuses every caller but the person's own browser session",
		func(method, path, body string, mod func(*http.Request)) {
			code, b, _ := req(method, path, body, mod)
			Expect(code).To(Equal(403), b)
			Expect(b).To(ContainSubstring("not_human_surface"))
			d, _, err := store.Get(ctx, owner, "notes")
			Expect(err).NotTo(HaveOccurred())
			Expect(d.Places()).To(BeEmpty())
			Expect(fake.tested).To(BeEmpty())
		},
		Entry("put with a bearer token", http.MethodPut, "notes/places", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }),
		Entry("put with an API key", http.MethodPut, "notes/places", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Set("X-Api-Key", "x") }),
		Entry("put without the confirmation", http.MethodPut, "notes/places", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Del(ConfirmHeader) }),
		Entry("put from a tool call", http.MethodPut, "notes/places", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Set("X-LocalAI-Tool-Call", "1") }),
		Entry("put from another site", http.MethodPut, "notes/places", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }),
		Entry("delete", http.MethodDelete, "notes/places/abc", ``, func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }),
		Entry("test", http.MethodPost, "notes/places/test", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }),
	)

	DescribeTable("refuses what is not the caller's or not known",
		func(method, path, body string, status int) {
			code, b, _ := req(method, path, body)
			Expect(code).To(Equal(status), b)
			Expect(fake.tested).To(BeEmpty())
		},
		Entry("an unknown add-on", http.MethodGet, "nope/places", ``, 404),
		Entry("an unknown add-on, test", http.MethodPost, "nope/places/test", `{"place":"inbox"}`, 404),
		Entry("an add-on that sends nothing", http.MethodGet, "chatonly/places", ``, 400),
		Entry("another person's place", http.MethodPut, "notes/places", `{"place":"theirs"}`, 404),
		Entry("another person's place, test", http.MethodPost, "notes/places/test", `{"place":"theirs"}`, 404),
		Entry("a choice the service refuses", http.MethodPut, "notes/places", `{"place":"inbox","answer":"nobody"}`, 400),
		Entry("no place at all", http.MethodPut, "notes/places", `{}`, 400),
		Entry("an unknown field", http.MethodPut, "notes/places", `{"place":"inbox","owner":"bob"}`, 400),
		Entry("no place to test", http.MethodPost, "notes/places/test", `{}`, 400),
	)

	It("refuses a chat place to a person without the connectors feature", func() {
		mayUse = false
		for _, path := range []string{"notes/places", "notes/places/test"} {
			method := http.MethodPut
			if strings.HasSuffix(path, "test") {
				method = http.MethodPost
			}
			code, b, _ := req(method, path, `{"place":"`+c1+`"}`)
			Expect(code).To(Equal(403), b)
		}
		code, body, _ := req(http.MethodGet, "notes/places", "")
		Expect(code).To(Equal(200), body)
		Expect(view(body).Places).To(HaveLen(1))
		Expect(view(body).Bindings).To(BeEmpty())
	})

	It("takes no typed chat, to grant or to test", func() {
		for _, r := range [][2]string{{http.MethodPut, "notes/places"}, {http.MethodPost, "notes/places/test"}} {
			code, b, _ := req(r[0], r[1], `{"binding":"mine","chat":"D9"}`)
			Expect(code).To(Equal(400), b)
		}
		Expect(fake.tested).To(BeEmpty())
		d, _, err := store.Get(ctx, owner, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(BeEmpty())
	})

	DescribeTable("removes a place also when the add-on no longer asks or the person lost it",
		func(id string) {
			d, err := store.ChangePlaces(ctx, owner, id, time.Now(), func([]delegations.Connection) ([]delegations.Connection, error) {
				return []delegations.Connection{{Binding: "mine", Places: []delegations.GrantedPlace{{Chat: "C1"}}}}, nil
			})
			Expect(err).NotTo(HaveOccurred())
			_, destination := d.PlaceSelectors("mine", d.Places()[0].Places[0])
			code, b, _ := req(http.MethodDelete, id+"/places/"+destination, "")
			Expect(code).To(Equal(200), b)
			d, _, err = store.Get(ctx, owner, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(d.Places()).To(BeEmpty())
		},
		Entry("no connector.notify any more", "chatonly"),
		Entry("no access to the add-on", "nope"),
	)

	It("asks no platform for a person without the connectors feature", func() {
		mayUse = false
		code, b, _ := req(http.MethodGet, "notes/places?refresh=true", "")
		Expect(code).To(Equal(200), b)
		Expect(fake.listed).To(BeZero())
		Expect(view(b).Places).To(HaveLen(1))
	})

	It("returns the real reason of a failed test", func() {
		fake.test = studio.PlaceTest{Delivery: delegations.Delivery{Reason: "channel_not_found", Error: "no such channel"}}
		code, body, _ := req(http.MethodPost, "notes/places/test", `{"place":"`+c1+`"}`)
		Expect(code).To(Equal(200), body)
		Expect(body).To(MatchJSON(`{"ok":false,"queued":false,"reason":"channel_not_found","error":"no such channel"}`))
	})

	It("tests the inbox in the person's language and keeps it for a granted inbox", func() {
		code, body, _ := req(http.MethodPut, "notes/places", `{"place":"inbox"}`)
		Expect(code).To(Equal(200), body)
		code, body, _ = req(http.MethodPost, "notes/places/test", `{"place":"inbox"}`, func(r *http.Request) { r.Header.Set("Accept-Language", "it-IT,it;q=0.9") })
		Expect(code).To(Equal(200), body)
		Expect(body).To(MatchJSON(`{"ok":true,"queued":false}`))
		Expect(inbox).To(Equal([]string{"notes: Messaggio di prova di LocalAI. I messaggi possono arrivarti qui."}))
		_, body, _ = req(http.MethodGet, "notes/places", "")
		Expect(view(body).Grants[0].LastDelivery.OK).To(BeTrue())
	})

	It("limits the test messages of one person", func() {
		for range PlaceTestsPerWindow {
			code, b, _ := req(http.MethodPost, "notes/places/test", `{"place":"`+c1+`"}`)
			Expect(code).To(Equal(200), b)
		}
		code, b, h := req(http.MethodPost, "notes/places/test", `{"place":"`+c1+`"}`)
		Expect(code).To(Equal(429), b)
		Expect(h.Get("Retry-After")).NotTo(BeEmpty())
		Expect(fake.tested).To(HaveLen(PlaceTestsPerWindow))
	})

	It("answers 503 without a connector service", func() {
		deps := PlaceDeps{Asks: func(context.Context, contract.Actor, string) (DelegationAsks, bool, error) {
			return DelegationAsks{Ops: []string{contract.ConnectorNotifyOp}}, true, nil
		}, Store: store, Owner: func(string) string { return owner }, Places: func() PlaceService { return nil }}
		x := echo.New()
		x.GET("/api/addons/:id/places", GetPlaces(deps, nil, WithOwnership(auth.AddonModeLocalOwner)))
		rec := httptest.NewRecorder()
		x.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/addons/notes/places", nil))
		Expect(rec.Code).To(Equal(503))
	})
})
