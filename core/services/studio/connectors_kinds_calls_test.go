package studio_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// slowKinds counts the Kinds calls and takes a while for each, as a node that
// asks the owner of the add-ons does.
type slowKinds struct {
	studio.ConnectorTransport
	calls atomic.Int64
	delay time.Duration
}

// countedKey marks the context of the request that a spec counts. The
// connector loops of the rig ask for the kinds too, and are not counted.
type countedKey struct{}

func (s *slowKinds) Kinds(ctx context.Context) ([]studio.ConnectorKind, error) {
	if ctx.Value(countedKey{}) != nil {
		s.calls.Add(1)
		time.Sleep(s.delay)
	}
	return s.ConnectorTransport.Kinds(ctx)
}

var _ = Describe("listing the connectors", func() {
	ctx := context.Background()

	list := func(n int, delay time.Duration) (*slowKinds, []studio.ConnectorInfo, time.Duration) {
		bot := newScriptedBot()
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		addon.Kind.ToolOnly = true // saved without an agent; also covers the tool-only reads
		var slow *slowKinds
		r := newConnRigOpts(newShared(), connStore(), studiobot.NewTransport(addon), connSay("never"), nil, func(o *studio.ConnectorOptions) {
			slow = &slowKinds{ConnectorTransport: o.Transport}
			o.Transport = slow
		})
		r.bot, r.untrusted = bot, true
		for i := range n {
			_, err := r.conns.CreateConnector(ctx, alice, studio.ConnectorInput{Kind: "telegram", Name: fmt.Sprintf("Bot %d", i), Token: botToken})
			Expect(err).NotTo(HaveOccurred())
		}
		slow.delay = delay
		slow.calls.Store(0)
		start := time.Now()
		all, err := r.conns.ListConnectors(context.WithValue(ctx, countedKey{}, true), alice)
		Expect(err).NotTo(HaveOccurred())
		return slow, all, time.Since(start)
	}

	It("asks for the kinds once, however many bindings there are", func() {
		for _, n := range []int{1, 6, 18} {
			slow, all, took := list(n, 50*time.Millisecond)
			Expect(all).To(HaveLen(n))
			fmt.Printf("bindings=%d calls=%d took=%s\n", n, slow.calls.Load(), took)
			Expect(slow.calls.Load()).To(BeEquivalentTo(1), "%d bindings", n)
		}
	})
	It("gives the same view of every binding as a list that asks each time", func() {
		_, all, _ := list(3, 0)
		for _, i := range all {
			Expect(i.Active).To(BeTrue())
			Expect(i.Kind).To(Equal("telegram"))
			Expect(i.Token).To(BeNil())
			Expect(i.HasToken).To(BeTrue())
		}
	})
	It("asks again on the next request", func() {
		bot := newScriptedBot()
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		addon.Kind.ToolOnly = true // saved without an agent; also covers the tool-only reads
		var slow *slowKinds
		r := newConnRigOpts(newShared(), connStore(), studiobot.NewTransport(addon), connSay("never"), nil, func(o *studio.ConnectorOptions) {
			slow = &slowKinds{ConnectorTransport: o.Transport}
			o.Transport = slow
		})
		r.bot, r.untrusted = bot, true
		_, err := r.conns.CreateConnector(ctx, alice, studio.ConnectorInput{Kind: "telegram", Name: "Bot", Token: botToken})
		Expect(err).NotTo(HaveOccurred())
		slow.calls.Store(0)
		for range 2 {
			_, err = r.conns.ListConnectors(context.WithValue(ctx, countedKey{}, true), alice)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(slow.calls.Load()).To(BeEquivalentTo(2))
	})
})
