// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The token budget of a page's call counts the usage that the model client
// reports for the turn, as it does for any chat, and stops the turn past it.
var _ = Describe("the budget of a page's call", func() {
	It("stops the turn once its usage passes the budget", func() {
		var svc *Service
		block := make(chan struct{})
		DeferCleanup(func() { close(block) })
		h := &studiotest.ToolHarness{Script: func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Tool: "spend", Args: `{}`}, {Block: block}}
		}}
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err = New(Deps{Store: st, Provider: provider.New(), StateDir: GinkgoT().TempDir(), Harness: h,
			HostTools: func(_ context.Context, a workspace.Actor) ([]session.Tool, error) {
				// A model request of the turn reports what it used, as the
				// model client does after each request.
				return []session.Tool{{Name: "spend", Schema: json.RawMessage(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (string, error) {
					svc.reportUsage(a, provider.Usage{PromptTokens: 400, CompletionTokens: 100}, "m", 0)
					return "spent", nil
				}}}, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(context.Background()) })

		end, err := svc.RunPageConversation(context.Background(), PageRun{User: "alice", Viewer: "bob", OriginID: "sdk/1/agent/x", Model: "m", Text: "spend", Budget: 100},
			func(PageRunEvent) {})
		Expect(err).To(MatchError(ErrPageRunBudget))
		Expect(end.Tokens).To(BeNumerically(">=", 500))
		chats, err := svc.ListChats(context.Background(), "alice", 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(chats).To(HaveLen(1))
		Eventually(func() bool {
			info, err := svc.Turn(context.Background(), "alice", chats[0].ID)
			return err == nil && !info.Running
		}, "10s").Should(BeTrue(), "the turn was stopped")
	})
})
