// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// countedCaps is a capability source that counts the questions it was asked,
// so a spec sees that a refused add-on is not looked up.
type countedCaps struct {
	capSet
	asked *atomic.Int32
}

func (c countedCaps) DeclaredTools(ctx context.Context, id string, gen uint64) ([]string, error) {
	c.asked.Add(1)
	return c.capSet.DeclaredTools(ctx, id, gen)
}

func (c countedCaps) DeclaredCapabilities(ctx context.Context, id string, gen uint64) (contract.Capabilities, error) {
	c.asked.Add(1)
	return c.capSet.DeclaredCapabilities(ctx, id, gen)
}

// accessCheck is the host's per-user add-on check of the specs: it refuses the
// add-ons of refused, fails like a store that cannot answer while down, and
// counts its calls.
type accessCheck struct {
	mu      sync.Mutex
	refused map[string]string
	down    bool
	calls   int
}

func (a *accessCheck) check(_ context.Context, actor contract.Actor, addonID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.down {
		return errors.New("permissions store down")
	}
	if a.refused[actor.UserID] == addonID {
		return fmt.Errorf("add-on not allowed: %w", ErrForbidden)
	}
	return nil
}

func (a *accessCheck) count() int { a.mu.Lock(); defer a.mu.Unlock(); return a.calls }

var _ = Describe("per-user add-on access at the gateway", Label("tools"), func() {
	ctx := context.Background()
	schema := func(s string) json.RawMessage { return json.RawMessage(s) }
	defs := []contract.ToolDefinition{
		{Name: "run", Kind: contract.ToolKindAction, Description: "x", InputSchema: schema(`{"type":"object","properties":{"command":{"type":"string"}},"additionalProperties":false}`)},
		{Name: "list", Kind: contract.ToolKindRead, Description: "x", InputSchema: schema(`{"type":"object","properties":{},"additionalProperties":false}`)},
	}
	actor := func(user string) contract.Actor {
		return contract.Actor{UserID: user, CredentialID: "c", Mode: "named-user"}
	}
	ok := func(context.Context, contract.Actor) error { return nil }
	type rig struct {
		g      *Gateway
		access *accessCheck
		asked  *atomic.Int32
		reads  func() int32
		acts   func() int32
	}
	build := func() rig {
		client := &actingClient{}
		asked := &atomic.Int32{}
		access := &accessCheck{refused: map[string]string{"bob": "sample"}}
		src := countedCaps{capSet: capSet{toolSet: toolSet{gen: 1, tools: map[string][]string{"sample": {"run", "list"}}}, defs: defs, actions: true}, asked: asked}
		g := &Gateway{Admission: &addonAdmitted{}, Resolver: strictResolver{}, Runtime: currentFixture{client}, Tools: src, Revalidate: ok, Access: access.check}
		return rig{g: g, access: access, asked: asked, reads: client.reads.Load, acts: client.acts.Load}
	}
	read := func(addon string) contract.Request {
		return contract.Request{AddonID: addon, Generation: 1, OperationID: "op", Action: "read", Arguments: json.RawMessage(`{"tool":"list"}`)}
	}
	act := func(addon string) contract.Request {
		return contract.Request{AddonID: addon, Generation: 1, OperationID: "op", Action: "act", Arguments: json.RawMessage(`{"tool":"run","command":"echo"}`)}
	}

	It("refuses Dispatch of a blocked add-on like an unknown one, before anything is looked up", func() {
		r := build()
		_, unknown := r.g.Dispatch(ctx, actor("alice"), read("nope"))
		Expect(unknown).To(MatchError(ErrForbidden))
		before := r.asked.Load()
		_, err := r.g.Dispatch(ctx, actor("bob"), read("sample"))
		Expect(err).To(Equal(unknown))
		Expect(StatusFor(err)).To(Equal(StatusFor(unknown)))
		Expect(r.asked.Load()).To(Equal(before))
		Expect(r.reads()).To(BeZero())
		// Another user, and another add-on of bob, still work.
		_, err = r.g.Dispatch(ctx, actor("alice"), read("sample"))
		Expect(err).NotTo(HaveOccurred())
		Expect(r.reads()).To(Equal(int32(1)))
	})

	It("refuses Act of a blocked add-on like an unknown one, and never runs the tool", func() {
		r := build()
		_, unknown := r.g.Act(ctx, actor("alice"), act("nope"))
		Expect(unknown).To(MatchError(ErrForbidden))
		before := r.asked.Load()
		_, err := r.g.Act(ctx, actor("bob"), act("sample"))
		Expect(err).To(Equal(unknown))
		Expect(r.asked.Load()).To(Equal(before))
		Expect(r.acts()).To(BeZero())
		_, err = r.g.Act(ctx, actor("alice"), act("sample"))
		Expect(err).NotTo(HaveOccurred())
		Expect(r.acts()).To(Equal(int32(1)))
	})

	// A person's call from an add-on page is the only live call that may run
	// a System operation. The mark gives no way past the check.
	It("refuses a call from an add-on page of a blocked add-on like any other call", func() {
		r := build()
		page := hostops.WithPageCall(ctx)
		_, unknown := r.g.Act(page, actor("alice"), act("nope"))
		Expect(unknown).To(MatchError(ErrForbidden))
		_, err := r.g.Act(page, actor("bob"), act("sample"))
		Expect(err).To(Equal(unknown))
		_, err = r.g.Dispatch(page, actor("bob"), read("sample"))
		Expect(err).To(Equal(unknown))
		Expect(r.acts()).To(BeZero())
		Expect(r.reads()).To(BeZero())
		_, err = r.g.Act(page, actor("alice"), act("sample"))
		Expect(err).NotTo(HaveOccurred())
		Expect(r.acts()).To(Equal(int32(1)))
	})

	It("is unavailable, not forbidden and not allowed, when the check cannot answer", func() {
		r := build()
		r.access.down = true
		_, err := r.g.Dispatch(ctx, actor("alice"), read("sample"))
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(err).NotTo(MatchError(ErrForbidden))
		_, err = r.g.Act(ctx, actor("alice"), act("sample"))
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(r.reads()).To(BeZero())
		Expect(r.acts()).To(BeZero())
	})

	It("asks again on every call", func() {
		r := build()
		for range 3 {
			_, _ = r.g.Dispatch(ctx, actor("alice"), read("sample"))
		}
		Expect(r.access.count()).To(BeNumerically(">=", 3))
	})

	It("does not ask for a call that names no add-on", func() {
		r := build()
		Expect(r.g.allowAddon(ctx, actor("bob"), "")).To(Succeed())
		Expect(r.access.count()).To(BeZero())
	})

	It("is checked by the owner, not by the frontend that forwards the call", func() {
		r := build()
		env := carrierFixtureWith(RelayLimits{}, func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(r.g)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		frontCalls := atomic.Int32{}
		front := &Gateway{Forward: env.carriers["front-a"], Revalidate: ok,
			Access: func(context.Context, contract.Actor, string) error { frontCalls.Add(1); return nil }}
		_, err := front.Dispatch(ctx, actor("bob"), read("sample"))
		Expect(err).To(MatchError(ErrForbidden))
		_, err = front.Act(ctx, actor("bob"), act("sample"))
		Expect(err).To(MatchError(ErrForbidden))
		_, err = front.Dispatch(ctx, actor("alice"), read("sample"))
		Expect(err).NotTo(HaveOccurred())
		Expect(frontCalls.Load()).To(BeZero())
		Expect(r.access.count()).To(BeNumerically(">=", 3))
		Expect(r.reads()).To(Equal(int32(1)))
		Expect(r.acts()).To(BeZero())
	})
})

var _ = Describe("per-user add-on access of the OAuth calls", func() {
	ctx := context.Background()
	ok := func(context.Context, contract.Actor) error { return nil }
	bob := contract.Actor{UserID: "bob", CredentialID: "c", Mode: "named-user"}

	It("asks on the owner for a call that names an add-on, from either side", func() {
		rec := &oauthRecorder{}
		access := &accessCheck{refused: map[string]string{"bob": "sample"}}
		owner := &Gateway{OAuthOwner: rec, Revalidate: ok, Access: access.check}
		_, cs := carrierFixture(func(c *Carrier) http.Handler {
			h, e := c.OwnerHandler(owner)
			Expect(e).NotTo(HaveOccurred())
			return h
		})
		front := &Gateway{Forward: cs["front-a"], Revalidate: ok}
		for _, g := range []*Gateway{owner, front} {
			for _, op := range []string{OAuthClientGet, OAuthClientSet} {
				_, err := g.OAuth(ctx, bob, OAuthCall{Op: op, AddonID: "sample"})
				Expect(err).To(MatchError(ErrForbidden), op)
			}
		}
		Expect(rec.calls).To(BeEmpty())
		access.mu.Lock()
		access.down = true
		access.mu.Unlock()
		for _, g := range []*Gateway{owner, front} {
			_, err := g.OAuth(ctx, bob, OAuthCall{Op: OAuthClientGet, AddonID: "other"})
			Expect(err).To(MatchError(ErrUnavailable))
			Expect(err).NotTo(MatchError(ErrForbidden))
		}
		Expect(rec.calls).To(BeEmpty())
		access.mu.Lock()
		access.down = false
		access.mu.Unlock()
		_, err := front.OAuth(ctx, bob, OAuthCall{Op: OAuthClientGet, AddonID: "other"})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.calls).To(HaveLen(1))
	})
})
