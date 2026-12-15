//go:build auth

package application

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
)

// A turn that a start finds lost has no reply to the messaging app, so a
// message of another thread that waited behind it must not stay queued.
var _ = Describe("messages left behind by a lost turn, at startup", func() {
	ctx := context.Background()

	var (
		platform *reminderChats
		bindings connectors.Store
		agentDB  agents.Store
		state    string
	)
	newService := func(chats store.Store) *studio.Service {
		svc, err := studio.New(studio.Deps{Store: chats, Agents: agentDB, Provider: provider.New(), Harness: studiotest.NewGateHarness(),
			StateDir: state, Users: func(_ context.Context, id string) (*auth.User, error) { return &auth.User{ID: id}, nil }})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(svc.Close(ctx)).To(Succeed()) })
		return svc
	}
	// bind connects a bot, as an earlier life of the process did.
	bind := func() string {
		chats, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc := newService(chats)
		c, err := studio.NewConnectors(svc, studio.ConnectorOptions{Store: bindings, Transport: platform})
		Expect(err).NotTo(HaveOccurred())
		defer c.Close()
		svc.SetConnectors(c)
		ag, err := svc.SaveAgent(ctx, "alice", agents.Agent{Name: "Helper", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		info, err := c.CreateConnector(ctx, "alice", studio.ConnectorInput{Kind: "chatty", Name: "Chat",
			AgentID: ag.ID, Token: "token", AcceptAny: true, Enabled: true})
		Expect(err).NotTo(HaveOccurred())
		return info.ID
	}
	// lost leaves a connector chat whose turn of thread 7 is running and
	// holds a message of thread 8, in a JSON store under dir.
	lost := func(dir string) store.Store {
		binding := bind()
		chats, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(chats.CreateChat(ctx, session.ChatRecord{ID: "c1", Principal: "alice", Origin: session.OriginConnector, OriginID: binding})).To(Succeed())
		Expect(bindings.SetChat(ctx, binding, "place:c1", "G1\x1f7\x1f0")).To(Succeed())
		Expect(chats.ClaimTurn(ctx, "alice", "c1", "run1")).To(Succeed())
		_, err = chats.AddPendingFrom(ctx, "alice", "c1", "bravo", &session.Sender{ID: "U1", Name: "Bea",
			To: &session.Destination{Chat: "G1", Thread: "8", Sender: "U1"}})
		Expect(err).NotTo(HaveOccurred())
		return chats
	}
	start := func(chats store.Store) {
		c, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		app := &Application{applicationConfig: &config.ApplicationConfig{Context: c, DataPath: GinkgoT().TempDir(), SkipBindingCapsMigration: true}}
		app.studioConnStore = bindings
		app.startStudioConnectors(newService(chats))
		Expect(app.studioConnectors).NotTo(BeNil())
		DeferCleanup(app.studioConnectors.Close)
	}
	check := func(chats store.Store) {
		Eventually(func() ([]store.Pending, error) { return chats.Pending(ctx, "alice", "c1") }, 5*time.Second).Should(BeEmpty())
		Eventually(platform.messages, 5*time.Second).Should(ContainElement(And(
			HaveField("Thread", "8"), HaveField("Text", ContainSubstring("send your message again")))))
	}
	BeforeEach(func() {
		platform = &reminderChats{}
		DeferCleanup(UseConnectorTransportForTests(platform))
		var err error
		bindings, err = connectors.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		agentDB, err = agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		state = GinkgoT().TempDir()
	})

	It("asks for them again after the JSON store ended the turn when it loaded", func() {
		dir := GinkgoT().TempDir()
		lost(dir)
		again, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		start(again)
		check(again)
	})

	It("asks for them again when the turn was reaped before the connectors started", func() {
		chats := lost("")
		reaped, err := chats.ReapTurns(ctx, -time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(reaped).To(HaveLen(1))
		start(chats)
		check(chats)
	})
})
