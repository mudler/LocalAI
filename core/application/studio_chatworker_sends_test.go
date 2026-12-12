//go:build auth

package application

import (
	"context"
	"encoding/json"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("the connections of a chat worker", func() {
	var (
		chats         *reminderChats
		front, worker *Application
		binding       connectors.Binding
	)

	BeforeEach(func() {
		chats = &reminderChats{}
		DeferCleanup(UseConnectorTransportForTests(chats))
		db := filepath.Join(GinkgoT().TempDir(), "auth.db")
		data := GinkgoT().TempDir()
		newApp := func(opts ...config.AppOption) *Application {
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()), system.WithBackendPath(GinkgoT().TempDir()))
			Expect(err).NotTo(HaveOccurred())
			app, err := New(append([]config.AppOption{config.WithContext(ctx), config.WithSystemState(state), config.DisableMetricsEndpoint,
				config.WithDisableStats(true), config.WithDataPath(data), config.WithAuthEnabled(true), config.WithAuthDatabaseURL(db)}, opts...)...)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(app.Shutdown()).To(Succeed()) })
			return app
		}
		front, worker = newApp(), newApp(config.EnableChatWorker)

		ctx := context.Background()
		agent, err := front.StudioService().SaveAgent(ctx, "legacy-api-key", agents.Agent{Name: "Support", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		created, err := front.StudioConnectors().CreateConnector(ctx, "legacy-api-key", studio.ConnectorInput{
			Kind: "chatty", Name: "Support bot", Token: "token", AgentID: agent.ID, Enabled: true, AcceptAny: true,
			Caps:     []string{"talkback.channels"},
			Channels: []connectors.Channel{{ID: "C1", Label: "ops", Approved: true}},
		})
		Expect(err).NotTo(HaveOccurred())
		binding = created.Binding
	})

	sendMessage := func(c builtins.Chat, args string) {
		GinkgoHelper()
		b, ok := worker.StudioBuiltins().BuildOne(context.Background(), studio.SendMessageName, c)
		Expect(ok).To(BeTrue())
		Expect(b.OK).To(BeTrue(), "send_message is not offered on the chat worker: %s", b.Reason)
		_, err := b.Tool.Run(context.Background(), json.RawMessage(args))
		Expect(err).NotTo(HaveOccurred())
		Expect(chats.messages()).To(HaveLen(1))
		Expect(chats.messages()[0].Chat).To(Equal("C1"))
	}
	actor := workspace.Actor{Principal: "legacy-api-key", ChatID: "c1"}

	It("offers and delivers send_message in a turn of a connector chat", func() {
		sendMessage(builtins.Chat{Actor: actor, Origin: session.OriginConnector, OriginID: binding.ID},
			`{"text":"done","channel":"C1"}`)
	})

	It("lets the permissions of a connection be read, so a chat that may write is not denied", func() {
		sendMessage(builtins.Chat{Actor: actor}, `{"text":"done","connection":"`+binding.ID+`"}`)
	})

	It("runs no polling or migration of the connections", func() {
		Expect(worker.studioConnectorsStop).To(BeNil())
		Expect(worker.bindingCapsStop).To(BeNil())
	})
})
