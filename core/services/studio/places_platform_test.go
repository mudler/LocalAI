// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// listingTransport answers the op places per binding, as add-ons do.
type listingTransport struct {
	*studiobot.BotTransport
	mu     sync.Mutex
	calls  map[string]int
	answer func(ctx context.Context, binding string) (contract.ConnectorResponse, error)
}

func (t *listingTransport) Call(ctx context.Context, s studio.ConnectorCallScope, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	if req.Op != contract.ConnectorOpPlaces {
		return t.BotTransport.Call(ctx, s, req)
	}
	t.mu.Lock()
	t.calls[s.BindingID]++
	t.mu.Unlock()
	return t.answer(ctx, s.BindingID)
}

func (t *listingTransport) count(binding string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls[binding]
}

var _ = Describe("places the platform reports", func() {
	ctx := context.Background()

	var (
		sh    *shared
		store connectors.Store
		conns *studio.Connectors
		tr    *listingTransport
		lists map[string]contract.ConnectorResponse
	)

	BeforeEach(func() {
		sh = newShared()
		r := sh.rig(nil, studio.TriggerOptions{})
		store = connStore()
		lists = map[string]contract.ConnectorResponse{}
		tr = &listingTransport{calls: map[string]int{},
			BotTransport: studiobot.NewTransport(studiobot.Addon{ID: "pigeon", Kind: contract.ConnectorKind{ID: "pigeon", Title: "Pigeon", Delivery: contract.DeliveryPull}})}
		tr.answer = func(_ context.Context, binding string) (contract.ConnectorResponse, error) {
			return lists[binding], nil
		}
		var err error
		conns, err = studio.NewConnectors(r.svc, studio.ConnectorOptions{Store: store, Transport: tr, Clock: sh.clock.Now,
			PlacesTimeout: 200 * time.Millisecond, Logger: slog.New(slog.DiscardHandler)})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conns.Close)
	})

	put := func(b connectors.Binding) connectors.Binding {
		b.Owner, b.Kind, b.AddonID, b.Name, b.AgentID, b.Enabled = alice, "pigeon", "pigeon", b.ID, "agent-"+b.ID, true
		Expect(store.PutBinding(ctx, b)).To(Succeed())
		// The call carries the stored token.
		token, err := conns.SealTokenForTest(ctx, b, "made-up-token")
		Expect(err).NotTo(HaveOccurred())
		b.Token = token
		Expect(store.PutBinding(ctx, b)).To(Succeed())
		return b
	}
	places := func() (map[string]studio.Place, []studio.PlaceIssue) {
		out, issues, err := conns.Places(ctx, alice, studio.PlaceQuery{})
		Expect(err).NotTo(HaveOccurred())
		chats := map[string]studio.Place{}
		for _, p := range out {
			if p.Type != studio.PlaceInbox {
				chats[p.Binding+" "+p.Chat] = p
			}
		}
		return chats, issues
	}
	found := func(p ...contract.ConnectorPlace) contract.ConnectorResponse {
		return contract.ConnectorResponse{Places: p}
	}

	It("merges them into the places of the connection", func() {
		put(connectors.Binding{ID: "b1", Channels: []connectors.Channel{{ID: "C1", Label: "#ops"}}})
		Expect(store.NoteChat(ctx, connectors.KnownChat{Binding: "b1", Chat: "C3", LastSeen: sh.clock.Now()})).To(Succeed())
		lists["b1"] = found(contract.ConnectorPlace{ID: "C1", Name: "ops"}, contract.ConnectorPlace{ID: "C2", Name: "\u202enew\nroom", Private: true}, contract.ConnectorPlace{ID: "C3", Name: "lab"})
		got, issues := places()
		Expect(issues).To(BeEmpty())
		Expect(got).To(HaveLen(3))
		Expect(got["b1 C1"]).To(And(HaveField("Type", studio.PlaceChannel), HaveField("Name", "#ops"), HaveField("Unverified", true)))
		Expect(got["b1 C2"]).To(And(HaveField("Type", studio.PlaceChannel), HaveField("Name", "#newroom"), HaveField("Unverified", true), HaveField("Suggested", false), HaveField("Unknown", false)))
		// Only strangers wrote there: the platform does not make it accepted.
		Expect(got["b1 C3"]).To(And(HaveField("Unknown", true), HaveField("Name", "\u201clab\u201d")))
	})

	It("keeps a connection with a missing scope and says which to add", func() {
		put(connectors.Binding{ID: "b1", Channels: []connectors.Channel{{ID: "C1"}}})
		put(connectors.Binding{ID: "b2"})
		lists["b1"] = contract.ConnectorResponse{Error: &contract.ConnectorError{Code: contract.ConnectorMissingScope, Scope: "groups:read"}}
		lists["b2"] = found(contract.ConnectorPlace{ID: "C2", Name: "two"})
		got, issues := places()
		Expect(got).To(HaveKey("b1 C1"))
		Expect(got).To(HaveKey("b2 C2"))
		Expect(issues).To(Equal([]studio.PlaceIssue{{Binding: "b1", Reason: studio.DestinationMissingScope, Scope: "groups:read"}}))
		// The cached answer says the same.
		_, issues = places()
		Expect(issues).To(HaveLen(1))
		Expect(tr.count("b1")).To(Equal(1))
	})

	It("says when a list is not complete, and asks again soon", func() {
		put(connectors.Binding{ID: "b1"})
		lists["b1"] = contract.ConnectorResponse{Places: []contract.ConnectorPlace{{ID: "C1"}}, Truncated: true}
		got, issues := places()
		Expect(got).To(HaveKey("b1 C1"))
		Expect(issues).To(Equal([]studio.PlaceIssue{{Binding: "b1", Reason: studio.DestinationPartialList}}))
		sh.clock.Advance(20 * time.Second)
		places()
		Expect(tr.count("b1")).To(Equal(2))
	})

	It("keeps the channels that come with a missing scope", func() {
		put(connectors.Binding{ID: "b1"})
		lists["b1"] = contract.ConnectorResponse{Places: []contract.ConnectorPlace{{ID: "C1", Name: "ops"}},
			Error: &contract.ConnectorError{Code: contract.ConnectorMissingScope, Scope: "groups:read"}}
		got, issues := places()
		Expect(got).To(HaveKey("b1 C1"))
		Expect(issues).To(Equal([]studio.PlaceIssue{{Binding: "b1", Reason: studio.DestinationMissingScope, Scope: "groups:read"}}))
	})

	It("does not use the answer of an earlier grant of an OAuth connection", func() {
		b := put(connectors.Binding{ID: "b1"})
		b.AuthKind, b.Token = connectors.AuthOAuth2, nil
		grant := connectors.Grant{Binding: b.ID, Owner: b.Owner, AddonID: b.AddonID}
		_, err := store.PutGrant(ctx, grant)
		Expect(err).NotTo(HaveOccurred())
		first, ok := conns.PlacesKeyForTest(ctx, b)
		Expect(ok).To(BeTrue())
		_, err = store.PutGrant(ctx, grant)
		Expect(err).NotTo(HaveOccurred())
		second, ok := conns.PlacesKeyForTest(ctx, b)
		Expect(ok).To(BeTrue())
		Expect(second).NotTo(Equal(first))
	})

	It("does not fail for an add-on that cannot list, an old one or an error", func() {
		for _, id := range []string{"old", "none", "bad"} {
			put(connectors.Binding{ID: id, Channels: []connectors.Channel{{ID: "C-" + id}}})
		}
		tr.answer = func(_ context.Context, binding string) (contract.ConnectorResponse, error) {
			switch binding {
			case "old":
				return contract.ConnectorResponse{}, connectors.ErrForbidden
			case "none":
				return contract.ConnectorResponse{Error: &contract.ConnectorError{Code: contract.ConnectorUnsupported}}, nil
			}
			return contract.ConnectorResponse{}, errors.New("broken")
		}
		got, issues := places()
		Expect(issues).To(BeEmpty())
		Expect(got).To(HaveLen(3))
	})

	It("asks the connections at once and does not wait for a slow one", func() {
		var ids []string
		for i := range 4 {
			ids = append(ids, fmt.Sprintf("b%d", i))
			put(connectors.Binding{ID: ids[i], Channels: []connectors.Channel{{ID: "C1"}}})
		}
		tr.answer = func(ctx context.Context, _ string) (contract.ConnectorResponse, error) {
			<-ctx.Done()
			return contract.ConnectorResponse{}, ctx.Err()
		}
		began := time.Now()
		got, _ := places()
		Expect(got).To(HaveLen(4))
		Expect(time.Since(began)).To(BeNumerically("<", 600*time.Millisecond))
	})

	It("asks again after a while, and does not ask for a connection that is off", func() {
		b := put(connectors.Binding{ID: "b1"})
		off := put(connectors.Binding{ID: "off"})
		off.Enabled = false
		Expect(store.PutBinding(ctx, off)).To(Succeed())
		lists["b1"] = found(contract.ConnectorPlace{ID: "C1"})
		places()
		places()
		Expect(tr.count(b.ID)).To(Equal(1))
		sh.clock.Advance(2 * time.Minute)
		places()
		Expect(tr.count(b.ID)).To(Equal(2))
		Expect(tr.count("off")).To(BeZero())
	})

	It("trusts no bound of the add-on", func() {
		put(connectors.Binding{ID: "b1"})
		var many []contract.ConnectorPlace
		for i := range contract.MaxConnectorPlaces + 10 {
			many = append(many, contract.ConnectorPlace{ID: fmt.Sprintf("C%d", i), Name: strings.Repeat("n", 500)})
		}
		lists["b1"] = found(many...)
		got, _ := places()
		Expect(got).To(HaveLen(contract.MaxConnectorPlaces))
		Expect([]rune(got["b1 C0"].Name)).To(HaveLen(80))
		lists["b1"] = contract.ConnectorResponse{Error: &contract.ConnectorError{Code: contract.ConnectorMissingScope, Scope: "<script>"}}
		sh.clock.Advance(2 * time.Minute)
		_, issues := places()
		Expect(issues).To(Equal([]studio.PlaceIssue{{Binding: "b1", Reason: studio.DestinationMissingScope}}))
	})
})
