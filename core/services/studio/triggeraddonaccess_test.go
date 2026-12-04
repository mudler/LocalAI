// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("trigger destinations and the add-ons a user may use", func() {
	ctx := context.Background()

	It("shows a connection of a refused add-on as one whose add-on does not run", func() {
		gate := &addonGate{}
		c := &callScript{}
		bot := newScriptedBot()
		r := newConnRigOpts(newShared(), connStore(), studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()}), c.script, nil,
			func(o *studio.ConnectorOptions) { o.Access = gate.check })
		r.bot = bot
		b := r.bind(studio.ConnectorInput{Name: "bot", Kind: "telegram", Token: botToken, AgentID: r.agentID()})

		got, err := r.host.Destinations(ctx, alice, r.agentID(), "")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Connections).To(HaveLen(1))
		Expect(got.Connections[0].CanReceiveReports).To(BeTrue())

		offered := func() string {
			chat := create(r.svc, alice)
			res := c.call(r.trigRig, chat, "list_connections", `{}`)
			Expect(res.Err).To(BeNil(), "%+v", res)
			return res.Out
		}

		Expect(offered()).To(ContainSubstring(`"kinds_that_can_receive_reports":["telegram"]`))

		gate.set(true, false)
		Expect(offered()).To(ContainSubstring(`"kinds_that_can_receive_reports":null`))
		got, err = r.host.Destinations(ctx, alice, r.agentID(), "")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Connections).To(HaveLen(1))
		d := got.Connections[0]
		Expect(d.ID).To(Equal(b.ID))
		Expect(d.CanReceiveReports).To(BeFalse())
		Expect(d.KindTitle).To(BeEmpty())
		Expect(d.Reason).To(Equal(studio.DestinationAddonOff))

		reports := triggers.Trigger{Owner: alice, Route: triggers.Route{Target: triggers.TargetChannel, Connection: b.ID, Channel: "1"}}
		gate.set(false, false)
		Expect(r.host.DeliveryOf(ctx, reports).ConnectionKindTitle).NotTo(BeEmpty())
		gate.set(false, true)
		Expect(r.host.DeliveryOf(ctx, reports).ConnectionKindTitle).To(BeEmpty())
		_, err = r.host.Destinations(ctx, alice, r.agentID(), "")
		Expect(err).To(MatchError(gateway.ErrUnavailable))
	})
})
