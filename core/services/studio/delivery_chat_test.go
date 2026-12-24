// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/slack/slacktest"
	slack "github.com/mudler/LocalAI/addons/slack/transport"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// The owner reads and changes where add-ons reach them by asking in a chat.
// The model only proposes; the host asks and the owner confirms.
var _ = Describe("delivery places from a chat", func() {
	ctx := context.Background()
	const bob = "bob"

	type rig struct {
		r     *connRig
		slack *slacktest.Server
		store *delegations.FileStore
		b     connectors.Binding
		// call is the arguments of the delivery call of the next turns.
		call *string
		// hold, when set, keeps a turn running before its call.
		hold chan struct{}
		// noConnectors takes the connections feature from the account.
		noConnectors *atomic.Bool
		twice        *atomic.Bool
	}

	// setup is a Slack bot: U1 is the owner, U2 a verified person, U3 an
	// allowed one. C2 is listed on the connection, C5 is not.
	setup := func() *rig {
		f := slacktest.New()
		DeferCleanup(f.Close)
		f.AddApp(slacktest.App{Bot: slackBot, AppToken: slackApp, UserID: "UBOT"})
		for _, u := range []string{"U1", "U2", "U3"} {
			f.AddUser(u, u, u)
		}
		rt := slack.New(&slack.API{BaseURL: f.URL, FilesHost: f.FilesHost})
		DeferCleanup(rt.Close)
		store, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		x := &rig{slack: f, store: store, call: new(string), noConnectors: &atomic.Bool{}, twice: &atomic.Bool{}}
		script := func(workspace.Actor, string) []studiotest.ToolStep {
			steps := []studiotest.ToolStep{{Block: x.hold}, {Tool: "delivery", Args: *x.call}}
			if x.twice.Load() {
				steps = append(steps, studiotest.ToolStep{Tool: "delivery", Args: *x.call})
			}
			return append(steps, studiotest.ToolStep{Say: "Done talking."})
		}
		sh := newShared()
		sh.deps = func(d *studio.Deps) {
			d.Clock = sh.clock.Now
			if d.Users == nil {
				d.Users = func(_ context.Context, id string) (*auth.User, error) { return &auth.User{ID: id}, nil }
				d.Allowed = nil
			}
			allowed := d.Allowed
			d.Allowed = func(u *auth.User, feature string) bool {
				if feature == auth.FeatureConnectors && x.noConnectors.Load() {
					return false
				}
				return allowed == nil || allowed(u, feature)
			}
		}
		x.r = newConnRigOpts(sh, connStore(), studiobot.NewTransport(studiobot.Slack(rt)), script, nil, func(o *studio.ConnectorOptions) {
			o.AddonActions = store
			o.RatePerMinute = 100
			o.MessagingAddons = func(_ context.Context, owner string) ([]studio.MessagingAddon, error) {
				return []studio.MessagingAddon{{ID: "notes", Name: "Notes"}, {ID: "board", Name: "Board"}}, nil
			}
		})
		x.r.untrusted = true
		x.b = x.r.bind(studio.ConnectorInput{Name: "Bender", Kind: "slack", Token: slackBot + " " + slackApp, Allow: []string{"U1", "U2", "U3"}})
		cur, err := x.r.store.GetBinding(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		now := x.r.sh.clock.Now()
		cur.Channels = []connectors.Channel{{ID: "C2", Label: "ops"}}
		cur.Paired = []connectors.PairedSender{{SenderID: "U1", At: now, Chat: "D1", Me: true}, {SenderID: "U2", At: now, Chat: "D2"}}
		Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
		waitFor("the Socket Mode link", func() bool { return f.Connected(slackApp) })
		return x
	}
	texts := func(x *rig) []string {
		var out []string
		for _, p := range (&slackRig{connRig: x.r, slack: x.slack}).answers() {
			out = append(out, p.Channel+": "+p.Text)
		}
		return out
	}
	said := func(x *rig, channel, part string) func() bool {
		return func() bool {
			return slices.ContainsFunc(texts(x), func(t string) bool { return strings.HasPrefix(t, channel+": ") && strings.Contains(t, part) })
		}
	}
	mention := func(x *rig, channel, user, text string) {
		x.slack.Push(slackApp, slacktest.Mention(channel, user, "UBOT", text, ""))
	}
	// thread is the thread of the confirmation, where its answer is written.
	thread := func(x *rig, channel string) string {
		GinkgoHelper()
		var out string
		waitFor("the confirmation", func() bool {
			for _, p := range (&slackRig{connRig: x.r, slack: x.slack}).answers() {
				if p.Channel == channel && strings.Contains(p.Text, "confirm ") {
					out = p.Thread
					return true
				}
			}
			return false
		})
		return out
	}
	answer := func(x *rig, channel, user, text string) {
		x.slack.Push(slackApp, slacktest.Mention(channel, user, "UBOT", text, thread(x, channel)))
	}
	results := func(x *rig) []studiotest.ToolResult { return x.r.h.ResultsFor("delivery") }
	// turn writes as user and returns what the tool call of that turn said.
	turn := func(x *rig, channel, user, args string) string {
		GinkgoHelper()
		before := len(results(x))
		*x.call = args
		if strings.HasPrefix(channel, "D") {
			x.slack.Push(slackApp, slacktest.DM(channel, user, "please"))
		} else {
			mention(x, channel, user, "please")
		}
		waitFor("the tool call", func() bool { return len(results(x)) > before })
		waitFor("the end of the turn", func() bool {
			return len(slices.DeleteFunc(texts(x), func(t string) bool { return !strings.HasSuffix(t, "Done talking.") })) > before
		})
		res := results(x)[before]
		if res.Err != nil {
			return "error: " + res.Err.Error()
		}
		return res.Out
	}
	proposals := func(x *rig, user string) []contract.ChangeProposal {
		list, err := x.r.svc.Changes().List(ctx, user)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	places := func(x *rig) []string {
		d, _, err := x.store.Get(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		var out []string
		for _, c := range d.Places() {
			for _, p := range c.Places {
				out = append(out, p.Chat+"/"+p.Answer)
			}
		}
		return out
	}
	const addHere = `{"action":"propose","op":"add","addon":"Notes","place":"here"}`
	pending := func(x *rig) contract.ChangeProposal {
		GinkgoHelper()
		list := proposals(x, alice)
		Expect(list).To(HaveLen(1))
		Expect(list[0].Status).To(Equal(contract.ProposalPending))
		return list[0]
	}

	confirm := func(x *rig, channel string) {
		GinkgoHelper()
		list := proposals(x, alice)
		p := list[slices.IndexFunc(list, func(p contract.ChangeProposal) bool { return p.Status == contract.ProposalPending })]
		waitFor("the confirmation", said(x, channel, "confirm "+studio.ChangeCode(p.ID)))
		word := "confirm " + studio.ChangeCode(p.ID)
		if strings.HasPrefix(channel, "D") {
			x.slack.Push(slackApp, slacktest.DM(channel, "U1", word))
		} else {
			x.slack.Push(slackApp, slacktest.Mention(channel, "U1", "UBOT", word, threadOfCode(x.r, x.slack, channel, studio.ChangeCode(p.ID))))
		}
		waitFor("the change", func() bool {
			return slices.ContainsFunc(proposals(x, alice), func(q contract.ChangeProposal) bool { return q.ID == p.ID && q.Status == contract.ProposalApplied })
		})
	}

	It("receives what the add-on sends without naming a destination, once confirmed in a chat", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		confirm(x, "C5")
		unnamedSend(x.r, x.store, "the weekly report")
		waitFor("the report in the place", said(x, "C5", "the weekly report"))
	})

	It("turns receiving on for a place that the add-on asked for", func() {
		x := setup()
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		turn(x, "C5", "U1", `{"action":"propose","op":"add","addon":"Notes","place":"#ops"}`)
		confirm(x, "C5")
		unnamedSend(x.r, x.store, "the weekly report")
		waitFor("the report in the place", said(x, "C2", "the weekly report"))
	})

	It("says at a removal what may still send there or elsewhere", func() {
		x := setup()
		_, err := x.store.Put(ctx, alice, "notes", x.b.ID, "", x.r.sh.clock.Now())
		Expect(err).NotTo(HaveOccurred())
		turn(x, "C5", "U1", addHere)
		confirm(x, "C5")
		Expect(turn(x, "D1", "U1", `{"action":"list","addon":"Notes"}`)).To(ContainSubstring("own settings"))
		out := turn(x, "D1", "U1", `{"action":"propose","op":"remove","addon":"Notes","place":"#ops","bot":"Bender"}`)
		Expect(out).To(ContainSubstring("no such place"))
		out = turn(x, "D1", "U1", `{"action":"propose","op":"remove","addon":"Notes","place":"`+studio.PlaceIDOf(x.b.ID, "C5")+`"}`)
		Expect(out).To(ContainSubstring("own settings"))
		waitFor("the confirmation", said(x, "D1", "Bender is a default connection"))
		Expect(said(x, "D1", "own settings may still send")()).To(BeTrue())
		before := len(texts(x))
		confirm(x, "D1")
		waitFor("the end", func() bool {
			return slices.ContainsFunc(texts(x)[before:], func(t string) bool { return strings.Contains(t, "Done.") && strings.Contains(t, "own settings") })
		})
	})

	It("tells a sender who may be the owner how to be recognised", func() {
		x := setup()
		out := turn(x, "C5", "U2", `{"action":"list","addon":"Notes"}`)
		Expect(out).To(ContainSubstring("This is me"))
		Expect(out).NotTo(ContainSubstring("Bender"))
	})

	It("refuses the confirm once the account lost the connections feature", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		p := pending(x)
		x.noConnectors.Store(true)
		_, err := x.r.svc.Changes().Confirm(studio.WithDeliveryConfirm(ctx), alice, p.ID)
		Expect(err).To(HaveOccurred())
		Expect(places(x)).To(BeEmpty())
	})

	It("proposes here in an unlisted channel, and the confirmed place gets a line", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		p := pending(x)
		Expect(p.Kind).To(Equal(contract.ChangeDelivery))
		Expect(places(x)).To(BeEmpty())
		waitFor("the confirmation", said(x, "C5", "confirm "+studio.ChangeCode(p.ID)))
		answer(x, "C5", "U1", "confirm "+studio.ChangeCode(p.ID))
		waitFor("the line to the new place", said(x, "C5", "Messages from Notes"))
		Expect(places(x)).To(Equal([]string{"C5/me"}))
		cur, err := x.r.store.GetBinding(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(cur.Channels).To(HaveLen(1), "the channel must not be listed on the connection")
	})

	It("takes Cancel, and the tap of a button", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		p := pending(x)
		tap := func(user, verb string) {
			Expect(x.r.conns.Ingest(ctx, x.b.AddonID, contract.ConnectorInbound{BindingID: x.b.ID, ConnectorMessage: contract.ConnectorMessage{
				Chat: "C5", Thread: thread(x, "C5"), SenderID: user, Mention: true, Group: true, Action: "dlv:" + verb + ":" + studio.ChangeCode(p.ID)}})).To(Succeed())
		}
		tap("U2", "yes")
		waitFor("the refusal", said(x, "C5", "Only the person who set up this bot"))
		Expect(pending(x).ID).To(Equal(p.ID))
		tap("U1", "no")
		waitFor("the cancel", func() bool { return proposals(x, alice)[0].Status == contract.ProposalDismissed })
		Expect(places(x)).To(BeEmpty())
	})

	DescribeTable("refuses anyone who is not the owner at propose time",
		func(user string) {
			x := setup()
			for _, args := range []string{addHere, `{"action":"list"}`, `{"action":"places"}`} {
				out := turn(x, "C5", user, args)
				Expect(out).To(ContainSubstring("Only the person who set up this bot"), args)
				Expect(out).NotTo(ContainSubstring("ops"), args)
				Expect(out).NotTo(ContainSubstring("C2"), args)
			}
			Expect(proposals(x, alice)).To(BeEmpty())
		},
		Entry("a verified person who is not me", "U2"),
		Entry("an unverified sender", "U3"),
	)

	DescribeTable("refuses anyone who is not the owner at confirm time",
		func(user string) {
			x := setup()
			turn(x, "C5", "U1", addHere)
			p := pending(x)
			answer(x, "C5", user, "confirm "+studio.ChangeCode(p.ID))
			waitFor("the refusal", said(x, "C5", "Only the person who set up this bot"))
			Expect(pending(x).ID).To(Equal(p.ID))
			Expect(places(x)).To(BeEmpty())
		},
		Entry("a verified person who is not me", "U2"),
		Entry("an unverified sender", "U3"),
	)

	It("refuses the confirm of an owner whose verification ended", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		p := pending(x)
		cur, err := x.r.store.GetBinding(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		cur.Paired[0].Me = false
		Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
		answer(x, "C5", "U1", "confirm "+studio.ChangeCode(p.ID))
		waitFor("the refusal", said(x, "C5", "Only the person who set up this bot"))
		Expect(places(x)).To(BeEmpty())
	})

	It("ignores a chat ID that the model supplies", func() {
		x := setup()
		for _, args := range []string{
			`{"action":"propose","op":"add","addon":"Notes","place":"C9"}`,
			`{"action":"propose","op":"add","addon":"Notes","place":"D2"}`,
			`{"action":"propose","op":"add","addon":"Notes","chat":"C9"}`,
		} {
			Expect(turn(x, "D1", "U1", args)).To(HavePrefix("error: "), args)
		}
		Expect(proposals(x, alice)).To(BeEmpty())
		// With here, the chat is the one the message came from.
		turn(x, "C5", "U1", `{"action":"propose","op":"add","addon":"Notes","place":"here","chat":"C9"}`)
		p := pending(x)
		Expect(p.Content).To(ContainSubstring(studio.PlaceIDOf(x.b.ID, "C5")))
		Expect(p.Content).NotTo(ContainSubstring("C9"))
		Expect(p.Content).NotTo(ContainSubstring("C5"))
	})

	It("lists in a direct chat, and only what concerns the request in a shared one", func() {
		x := setup()
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2"), Answer: delegations.AnswerVerified})
		Expect(err).NotTo(HaveOccurred())
		_, _, err = x.r.conns.GrantPlace(ctx, alice, "board", studio.PlaceChoice{PlaceID: studio.PlaceInboxID})
		Expect(err).NotTo(HaveOccurred())

		out := turn(x, "D1", "U1", `{"action":"list"}`)
		Expect(out).To(And(ContainSubstring("Notes"), ContainSubstring("ops"), ContainSubstring("verified"), ContainSubstring("Board")))
		Expect(out).NotTo(ContainSubstring("C2"))

		Expect(turn(x, "C5", "U1", `{"action":"list"}`)).To(HavePrefix("error: "))
		out = turn(x, "C5", "U1", `{"action":"list","addon":"Board"}`)
		Expect(out).NotTo(ContainSubstring("ops"))
		Expect(turn(x, "C5", "U1", `{"action":"places"}`)).To(HavePrefix("error: "))
		Expect(turn(x, "D1", "U1", `{"action":"places"}`)).To(ContainSubstring("ops"))
	})

	It("proposes a removal and removes on confirm", func() {
		x := setup()
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		turn(x, "D1", "U1", `{"action":"propose","op":"remove","addon":"notes","place":"#ops"}`)
		p := pending(x)
		Expect(places(x)).To(HaveLen(1))
		x.slack.Push(slackApp, slacktest.DM("D1", "U1", "confirm "+studio.ChangeCode(p.ID)))
		waitFor("the removal", func() bool { return len(places(x)) == 0 })
	})

	// finished waits until a message of the owner had its turn.
	finished := func(x *rig, before int) {
		GinkgoHelper()
		waitFor("the turn of the answer", func() bool { return len(results(x)) > before })
	}

	It("takes no bare word, only the code or a button", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		p := pending(x)
		code := studio.ChangeCode(p.ID)
		answer(x, "C5", "U1", "yes")
		waitFor("the hint", func() bool {
			return len(slices.DeleteFunc(texts(x), func(t string) bool { return !strings.Contains(t, "confirm "+code) })) > 1
		})
		Expect(pending(x).ID).To(Equal(p.ID))
		Expect(places(x)).To(BeEmpty())
	})

	It("tells a stranger who says ok nothing about a waiting change", func() {
		x := setup()
		turn(x, "C5", "U1", addHere)
		p := pending(x)
		seen, before := len(texts(x)), len(results(x))
		*x.call = `{"action":"nothing"}`
		answer(x, "C5", "U3", "ok")
		finished(x, before) // the word goes to the agent as any other text
		for _, line := range texts(x)[seen:] {
			Expect(line).NotTo(Or(ContainSubstring(studio.ChangeCode(p.ID)), ContainSubstring("Only the person")))
		}
		Expect(pending(x).ID).To(Equal(p.ID))
	})

	It("cannot answer a confirmation that was never posted", func() {
		x := setup()
		x.slack.FailTimes("chat.postMessage", "channel_not_found", 100)
		*x.call = addHere
		before := len(results(x))
		mention(x, "C5", "U1", "please")
		finished(x, before)
		p := pending(x)
		x.slack.FailTimes("chat.postMessage", "channel_not_found", 0)
		Expect(said(x, "C5", "confirm "+studio.ChangeCode(p.ID))()).To(BeFalse(), "the prompt must be lost for this spec")
		for i, word := range []string{"yes", "confirm " + studio.ChangeCode(p.ID)} {
			*x.call = `{"action":"nothing"}`
			mention(x, "C5", "U1", word)
			waitFor("the word to reach the agent", func() bool { return len(results(x)) > before+1+i })
		}
		Expect(pending(x).ID).To(Equal(p.ID))
		Expect(places(x)).To(BeEmpty())
	})

	It("says who can read, what the add-on may send there and what everyone means", func() {
		x := setup()
		turn(x, "C5", "U1", `{"action":"propose","op":"add","addon":"Notes","place":"here","answer":"everyone"}`)
		waitFor("the confirmation", said(x, "C5", "confirm "))
		for _, want := range []string{"people you have not verified", "Notes may send any of its messages there", "approve work in your name"} {
			Expect(said(x, "C5", want)()).To(BeTrue(), want)
		}
	})

	It("shows the old and new level when only who may answer changes", func() {
		x := setup()
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		turn(x, "D1", "U1", `{"action":"propose","op":"add","addon":"Notes","place":"#ops","answer":"everyone"}`)
		p := pending(x)
		Expect(p.Content).To(ContainSubstring(`"oldAnswer":"me"`))
		Expect(p.Summary).To(And(ContainSubstring("from only you"), ContainSubstring("to everyone")))
		waitFor("the confirmation", said(x, "D1", "from only you to everyone"))
		Expect(said(x, "D1", "Now: #ops · Bender (only you). After: #ops · Bender (everyone in the chat)")()).To(BeTrue(), "%q", texts(x))
	})

	// A model that leaves a field out must not read the answer as "done".
	DescribeTable("names the field that a call lacks, and proposes nothing",
		func(args string, says ...string) {
			x := setup()
			out := turn(x, "D1", "U1", args)
			Expect(out).To(HavePrefix("error: "))
			for _, part := range says {
				Expect(out).To(ContainSubstring(part))
			}
			Expect(proposals(x, alice)).To(BeEmpty())
		},
		Entry("op", `{"action":"propose","addon":"Notes","place":"here"}`, `missing "op"`, `"add"`, `"remove"`, "Nothing was proposed"),
		Entry("action", `{"addon":"Notes"}`, `missing "action"`, `"list"`, `"places"`, `"propose"`),
		Entry("addon", `{"action":"propose","op":"add","place":"here"}`, `missing "addon"`, "Notes, Board"),
		Entry("place", `{"action":"propose","op":"add","addon":"Notes"}`, `missing "place"`, "here"),
		Entry("op, before the add-on", `{"action":"propose"}`, `missing "op"`),
	)

	DescribeTable("fills a field that only one value fits",
		func(args string) {
			x := setup()
			Expect(turn(x, "D1", "U1", args)).NotTo(HavePrefix("error: "))
			Expect(pending(x).Summary).To(HavePrefix("Send Notes messages to "))
		},
		Entry("the action of a call with an op", `{"op":"add","addon":"Notes","place":"inbox"}`),
		// Only an addition takes an answer.
		Entry("the op of a call with an answer", `{"action":"propose","addon":"Notes","place":"here","answer":"verified"}`),
	)

	It("keeps the proposal ID out of what the model reads", func() {
		x := setup()
		out := turn(x, "D1", "U1", addHere)
		Expect(out).NotTo(ContainSubstring(pending(x).ID))
		Expect(out).NotTo(ContainSubstring(studio.ChangeCode(pending(x).ID)))
	})

	It("cannot be proposed in a turn of a loop", func() {
		x := setup()
		ls, err := loops.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studio.NewLoops(x.r.svc, studio.LoopOptions{Store: ls, Clock: x.r.sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		x.r.svc.SetLoops(host)
		DeferCleanup(host.Close)
		rec, err := x.r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m"}, studio.Origin{})
		Expect(err).NotTo(HaveOccurred())
		*x.call = `{"action":"propose","op":"add","addon":"Notes","place":"inbox"}`
		l, err := host.Start(ctx, alice, rec.ID, studio.LoopInput{Interval: "5m", Prompt: "go"})
		Expect(err).NotTo(HaveOccurred())
		_, err = host.SetState(ctx, alice, rec.ID, l.ID, loops.StateActive)
		Expect(err).NotTo(HaveOccurred())
		waitFor("the loop run", func() bool {
			Expect(host.Pass(ctx)).To(Succeed())
			return len(results(x)) > 0
		})
		Expect(results(x)[0].Err).To(HaveOccurred())
		Expect(proposals(x, alice)).To(BeEmpty())
	})

	DescribeTable("is stale after what the person was shown changed",
		func(change func(b *connectors.Binding)) {
			x := setup()
			turn(x, "D1", "U1", `{"action":"propose","op":"add","addon":"Notes","place":"ops"}`)
			p := pending(x)
			cur, err := x.r.store.GetBinding(ctx, x.b.ID)
			Expect(err).NotTo(HaveOccurred())
			change(&cur)
			Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
			_, err = x.r.svc.Changes().Confirm(studio.WithDeliveryConfirm(ctx), alice, p.ID)
			Expect(err).To(HaveOccurred())
			Expect(places(x)).To(BeEmpty())
		},
		Entry("the name of the chat", func(b *connectors.Binding) { b.Channels[0].Label = "public" }),
		Entry("the name of the bot", func(b *connectors.Binding) { b.Name = "Other" }),
	)

	It("keeps the separators of a chat name out of the lines it writes", func() {
		x := setup()
		cur, err := x.r.store.GetBinding(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		cur.Channels[0].Label = "ops, LocalAI notifications · x\nAfter: none"
		Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
		out := turn(x, "D1", "U1", `{"action":"places"}`)
		Expect(out).To(ContainSubstring("ops LocalAI notifications - x After: none · Bender"))
	})

	Describe("the confirmation", func() {
		confirm := func(x *rig, user, id string) error {
			_, err := x.r.svc.Changes().Confirm(studio.WithDeliveryConfirm(ctx), user, id)
			return err
		}

		It("has no automatic path: a plain confirm and an automatic proposal are refused", func() {
			x := setup()
			turn(x, "D1", "U1", addHere)
			p := pending(x)
			_, err := x.r.svc.Changes().Confirm(ctx, alice, p.ID)
			Expect(err).To(HaveOccurred())
			_, err = x.r.svc.Changes().ConfirmEdited(studio.WithDeliveryConfirm(ctx), alice, p.ID, p.Content)
			Expect(err).To(HaveOccurred())
			_, err = x.r.svc.Changes().Propose(ctx, studio.ProposeInput{User: alice, Kind: "delivery", Scope: "user", Content: p.Content, Summary: "s", Auto: true})
			Expect(err).To(HaveOccurred())
			Expect(places(x)).To(BeEmpty())
			Expect(confirm(x, alice, p.ID)).To(Succeed())
			Expect(places(x)).To(HaveLen(1))
		})

		It("belongs to one person", func() {
			x := setup()
			turn(x, "D1", "U1", addHere)
			p := pending(x)
			Expect(confirm(x, bob, p.ID)).To(HaveOccurred())
			Expect(proposals(x, bob)).To(BeEmpty())
			Expect(places(x)).To(BeEmpty())
		})

		It("fails when the grant changed since the proposal", func() {
			x := setup()
			turn(x, "D1", "U1", addHere)
			p := pending(x)
			_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
			Expect(err).NotTo(HaveOccurred())
			Expect(confirm(x, alice, p.ID)).To(HaveOccurred())
			Expect(places(x)).To(Equal([]string{"C2/me"}))
		})

		It("fails when the connection was turned off since the proposal", func() {
			x := setup()
			turn(x, "D1", "U1", addHere)
			p := pending(x)
			cur, err := x.r.store.GetBinding(ctx, x.b.ID)
			Expect(err).NotTo(HaveOccurred())
			cur.Enabled = false
			Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
			Expect(confirm(x, alice, p.ID)).To(HaveOccurred())
			Expect(places(x)).To(BeEmpty())
		})

		It("expires", func() {
			x := setup()
			turn(x, "D1", "U1", addHere)
			p := pending(x)
			x.r.sh.clock.Advance(25 * time.Hour)
			Expect(confirm(x, alice, p.ID)).To(HaveOccurred())
			Expect(places(x)).To(BeEmpty())
		})
	})

	It("shows one card for a change that the model proposes twice", func() {
		x := setup()
		x.twice.Store(true)
		*x.call = `{"action":"propose","op":"add","addon":"Notes","place":"ops"}`
		rec, err := x.r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m"}, studio.Origin{})
		Expect(err).NotTo(HaveOccurred())
		cards := func() []string {
			var out []string
			for _, e := range toolEntries(x.r.svc, alice, rec.ID) {
				if e.Card != nil {
					out = append(out, e.Card.ID)
				}
			}
			return out
		}
		send := func(calls int) {
			GinkgoHelper()
			_, err := x.r.svc.Send(ctx, alice, rec.ID, "go")
			Expect(err).NotTo(HaveOccurred())
			waitFor("the tool calls", func() bool { return len(results(x)) == calls })
			idle(x.r.svc, alice, rec.ID)
		}
		send(2)
		p := pending(x)
		Expect(results(x)[1].Out).To(And(ContainSubstring("Already proposed"), ContainSubstring("Nothing changes yet")))
		Expect(cards()).To(Equal([]string{p.ID}))

		// Asked again later: the same proposal, shown once beside that answer.
		x.twice.Store(false)
		for i := range contract.MaxChangesPerHour {
			send(3 + i)
		}
		Expect(pending(x).ID).To(Equal(p.ID), "a repeat does not use up the hourly limit")
		Expect(cards()).To(HaveLen(1 + contract.MaxChangesPerHour))
		Expect(cards()).To(HaveEach(p.ID))
	})

	It("writes the confirmation again in a messaging app for the same request, of one proposal", func() {
		x := setup()
		turn(x, "D1", "U1", addHere)
		waitFor("the confirmation", said(x, "D1", "confirm "))
		Expect(turn(x, "D1", "U1", addHere)).To(ContainSubstring("Already proposed"))
		pending(x)
		waitFor("the second confirmation", func() bool {
			return len(slices.DeleteFunc(texts(x), func(t string) bool { return !strings.Contains(t, `"confirm `) })) == 2
		})
		Expect(slices.DeleteFunc(texts(x), func(t string) bool { return !strings.Contains(t, `"confirm `) })).To(HaveLen(2))
	})

	It("says that the places changed when a confirmation is too old", func() {
		x := setup()
		turn(x, "D1", "U1", addHere)
		p := pending(x)
		waitFor("the confirmation", said(x, "D1", "confirm "+studio.ChangeCode(p.ID)))
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		x.slack.Push(slackApp, slacktest.DM("D1", "U1", "confirm "+studio.ChangeCode(p.ID)))
		waitFor("the refusal", said(x, "D1", "The places changed after this was proposed, so nothing was saved."))
	})

	It("tells default places from places that only the add-on uses", func() {
		x := setup()
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		_, _, err = x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceInboxID, Receives: true})
		Expect(err).NotTo(HaveOccurred())
		out := turn(x, "D1", "U1", `{"action":"list","addon":"Notes"}`)
		lines := strings.Split(out, "\n")
		line := func(part string) string {
			GinkgoHelper()
			i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, part) })
			Expect(i).To(BeNumerically(">=", 0), out)
			return lines[i]
		}
		Expect(line("#ops")).To(ContainSubstring("not a default place"))
		Expect(line("LocalAI notifications")).To(And(ContainSubstring("default place"), Not(ContainSubstring("not a default"))))
	})

	It("is offered on the web without a chat to mean by here, and never to unattended runs", func() {
		x := setup()
		send := func(origin, args string) string {
			GinkgoHelper()
			before := len(results(x))
			*x.call = args
			rec, err := x.r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m"}, studio.Origin{Kind: origin, ID: "o"})
			Expect(err).NotTo(HaveOccurred())
			_, err = x.r.svc.Send(ctx, alice, rec.ID, "go")
			Expect(err).NotTo(HaveOccurred())
			waitFor("the tool call", func() bool { return len(results(x)) > before })
			if err := results(x)[before].Err; err != nil {
				return "error: " + err.Error()
			}
			Expect(x.r.h.ToolNames(rec.ID)).To(ContainElement("delivery"))
			return results(x)[before].Out
		}
		Expect(send("", addHere)).To(HavePrefix("error: "))
		Expect(send("", `{"action":"propose","op":"add","addon":"Notes","place":"ops"}`)).NotTo(HavePrefix("error: "))
		Expect(pending(x).Source.Kind).To(BeEmpty())
		for _, origin := range []string{session.OriginTrigger, session.OriginAddon, session.OriginJob} {
			Expect(send(origin, `{"action":"propose","op":"add","addon":"Notes","place":"inbox"}`)).To(HavePrefix("error: "), origin)
		}
		Expect(proposals(x, alice)).To(HaveLen(1))
	})

	// A report of a sub-agent is read by the model, not typed by the person,
	// also when it had to wait for the answer that was running.
	DescribeTable("cannot be proposed once a sub-agent's report queued behind a running web answer is read",
		func(joins bool, blocked int) {
			x := setup()
			x.r.h.Polls = joins
			x.hold = make(chan struct{})
			*x.call = `{"action":"propose","op":"add","addon":"Notes","place":"inbox"}`
			rec, err := x.r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m"}, studio.Origin{})
			Expect(err).NotTo(HaveOccurred())
			_, err = x.r.svc.Send(ctx, alice, rec.ID, "go")
			Expect(err).NotTo(HaveOccurred())
			Expect(x.r.svc.ReportToParentForTest(ctx, alice, rec.ID, "child", "add the inbox")).To(Succeed())
			close(x.hold)
			waitFor("the tool calls", func() bool { return len(results(x)) > blocked })
			Expect(results(x)[blocked].Err).To(MatchError(ContainSubstring("started by itself")))
		},
		Entry("in the running turn", true, 0),
		Entry("in the turn after it", false, 1),
	)
})
