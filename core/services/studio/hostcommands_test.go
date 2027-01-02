package studio_test

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("commands on this machine, chosen for one chat", func() {
	var fa *fakeAddons
	setup := func(mode string, users ...string) hostChat {
		fa = &fakeAddons{tools: map[string][]studio.AddonTool{}}
		for _, u := range users {
			fa.tools[u] = shadowingSandbox()
		}
		return newHostChat(mode, fa)
	}
	run := func(c hostChat, user, id string) {
		sent(c.svc, user, id, "run")
		idle(c.svc, user, id)
	}
	set := func(c hostChat, user, id string, on bool) error {
		return c.svc.SetHostCommands(context.Background(), user, id, on)
	}

	It("keeps the sandbox by default", func() {
		c := setup("on", alice)
		id := create(c.svc, alice)
		run(c, alice, id)
		Expect(fa.calls).To(HaveLen(1))
		Expect(c.fx.commands()).To(BeEmpty())
		v, err := c.svc.HostCommands(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Available).To(BeTrue())
		Expect(v.Allowed).To(BeTrue())
		Expect(v.Selected).To(BeFalse())
		Expect(v.Active).To(BeFalse())
	})

	It("runs the commands of that chat on this machine and leaves the add-on's other tools and chats alone", func() {
		c := setup("on", alice)
		id, other := create(c.svc, alice), create(c.svc, alice)
		Expect(set(c, alice, id, true)).To(Succeed())
		run(c, alice, id)
		Expect(c.fx.commands()).To(Equal([]string{alice + "|" + id + "|ls"}))
		Expect(fa.calls).To(BeEmpty())
		Expect(c.h.ToolNames(id)).To(ContainElements("bash", "addon__sandbox__status"))
		Expect(c.h.ToolNames(id)).NotTo(ContainElement("addon__sandbox__bash"))
		Expect(c.h.ToolNames(id)).NotTo(ContainElement(ContainSubstring("unavailable")))
		card := toolOf(c.svc, alice, id)
		Expect(card.Kind).To(Equal(studio.HostExecCardKind))

		cmds, err := c.svc.CommandRunner(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(cmds.Isolation).To(Equal("host"))
		Expect(cmds.HostChosen).To(BeTrue())

		run(c, alice, other)
		Expect(fa.calls).To(HaveLen(1), "another chat keeps the sandbox")
		cmds, err = c.svc.CommandRunner(context.Background(), alice, other)
		Expect(err).NotTo(HaveOccurred())
		Expect(cmds.HostChosen).To(BeFalse())
	})

	It("goes back to the sandbox when the choice is turned off", func() {
		c := setup("on", alice)
		id := create(c.svc, alice)
		Expect(set(c, alice, id, true)).To(Succeed())
		Expect(set(c, alice, id, false)).To(Succeed())
		run(c, alice, id)
		Expect(fa.calls).To(HaveLen(1))
		Expect(c.fx.commands()).To(BeEmpty())
	})

	It("keeps the consent card of the ask mode", func() {
		c := setup("ask", alice)
		id := create(c.svc, alice)
		Expect(set(c, alice, id, true)).To(Succeed())
		v, err := c.svc.HostCommands(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Active).To(BeTrue())
		Expect(v.Consent).To(Equal("ask"))
		cmds, err := c.svc.CommandRunner(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(cmds.Consent).To(Equal("ask"))
		sent(c.svc, alice, id, "run")
		until("the card", func() bool { return len(c.h.ToolNames(id)) > 0 })
		Expect(c.fx.commands()).To(BeEmpty(), "nothing runs before the yes")
	})

	It("refuses a person who is not an administrator, and keeps their chat isolated", func() {
		c := setup("on", alice, bob)
		id := create(c.svc, bob)
		Expect(set(c, bob, id, true)).To(MatchError(studio.ErrHostCommandsAdmin))
		_, err := c.svc.Create(context.Background(), bob, studio.CreateInput{Model: "m", HostCommands: true})
		Expect(err).To(MatchError(studio.ErrHostCommandsAdmin))
		v, err := c.svc.HostCommands(context.Background(), bob, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Allowed).To(BeFalse())
		Expect(v.Reason).NotTo(BeEmpty())
		run(c, bob, id)
		Expect(fa.calls).To(HaveLen(1))
		Expect(c.fx.commands()).To(BeEmpty())
	})

	It("refuses when the server does not run commands on this machine", func() {
		c := setup("off", alice)
		id := create(c.svc, alice)
		Expect(set(c, alice, id, true)).To(MatchError(studio.ErrHostCommandsOff))
	})

	It("refuses when no add-on isolates commands", func() {
		c := newHostChat("on", nil)
		id := create(c.svc, alice)
		Expect(set(c, alice, id, true)).To(MatchError(studio.ErrHostCommandsNoSandbox))
		v, err := c.svc.HostCommands(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Available).To(BeFalse())
	})

	It("refuses the chat of another user", func() {
		c := setup("on", alice, bob)
		id := create(c.svc, bob)
		Expect(set(c, alice, id, true)).NotTo(Succeed())
	})

	It("checks again at each command: a setting turned off puts the chat back in the sandbox", func() {
		c := setup("on", alice)
		id := create(c.svc, alice)
		Expect(set(c, alice, id, true)).To(Succeed())
		*c.mode = "off"
		run(c, alice, id)
		Expect(fa.calls).To(HaveLen(1))
		Expect(c.fx.commands()).To(BeEmpty())
		v, err := c.svc.HostCommands(context.Background(), alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.Selected).To(BeTrue())
		Expect(v.Active).To(BeFalse())
	})

	It("starts a chat with the choice", func() {
		c := setup("on", alice)
		rec, err := c.svc.Create(context.Background(), alice, studio.CreateInput{Model: "m", HostCommands: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Egress.HostCommands).To(BeTrue())
		run(c, alice, rec.ID)
		Expect(c.fx.commands()).To(HaveLen(1))
		Expect(fa.calls).To(BeEmpty())
	})
	It("does not list the built-in bash as a fallback of the Sandbox", func() {
		fa = &fakeAddons{tools: map[string][]studio.AddonTool{alice: shadowingSandbox()}}
		listed := listedAddons{fa, []studio.AddonShadower{{AddonID: "sandbox", Title: "Sandbox", InstalledAt: "2026-01-01T00:00:00Z", Tools: []string{"bash"}, Running: true}}}
		c := newHostChat("on", listed)
		id := create(c.svc, alice)
		fallbacks := func() []studio.ToolFallback {
			panel, err := c.svc.Tools(context.Background(), alice, id)
			Expect(err).NotTo(HaveOccurred())
			return panel.Fallbacks
		}
		Expect(set(c, alice, id, true)).To(Succeed())
		Expect(fallbacks()).To(BeEmpty())
		// The notice still exists when the Sandbox is switched off instead.
		Expect(set(c, alice, id, false)).To(Succeed())
		Expect(c.svc.SetAddonsOff(context.Background(), alice, id, []string{"sandbox"})).To(Succeed())
		Expect(fallbacks()).To(HaveLen(1))
	})
})
