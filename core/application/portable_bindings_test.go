// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type portableTransport struct {
	addon   string
	replies chan string
	polls   atomic.Int32
	refused atomic.Bool
}

func (t *portableTransport) Kinds(context.Context) ([]studio.ConnectorKind, error) {
	return []studio.ConnectorKind{{AddonID: t.addon, ConnectorKind: contract.ConnectorKind{ID: t.addon, Delivery: contract.DeliveryPull}}}, nil
}
func (t *portableTransport) Call(ctx context.Context, _ studio.ConnectorCallScope, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	switch req.Op {
	case contract.ConnectorOpMe:
		if t.refused.Load() {
			return contract.ConnectorResponse{Error: &contract.ConnectorError{Code: contract.ConnectorUnauthorized}}, nil
		}
	case contract.ConnectorOpPoll:
		t.polls.Add(1)
		if req.Offset == 42 && req.Token == "synthetic bot credential" {
			return contract.ConnectorResponse{Updates: []contract.ConnectorMessage{{Cursor: 42, SenderID: "123", Chat: "123", Direct: true, Text: "Hello"}}}, nil
		}
		<-ctx.Done()
		return contract.ConnectorResponse{}, ctx.Err()
	case contract.ConnectorOpSend:
		select {
		case t.replies <- req.Text:
		case <-ctx.Done():
		}
	}
	return contract.ConnectorResponse{MessageID: "1"}, nil
}

type portableInventoryHost struct{ recovery.Host }

func (portableInventoryHost) Info(_ context.Context, id string) (recovery.Info, error) {
	info := recovery.Info{Installed: true}
	info.Receipt.Manifest.ID = id
	return info, nil
}

var _ = Describe("portable connector migration", func() {
	It("lists installed packages through the application OAuth purge wrapper", func() {
		rec, err := recovery.New(recovery.Config{Root: GinkgoT().TempDir(), Host: portableInventoryHost{}, Admin: func(context.Context, recovery.Actor) error { return nil }})
		Expect(err).NotTo(HaveOccurred())
		rec.SetPolicy(oauthPurgePort{PortablePolicy: &policy.RecoveryPort{}})
		out, err := rec.Portable(context.Background(), recovery.Actor{}, "inventory", recovery.PortableRequest{IDs: []string{"fixture"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Blockers).To(BeEmpty())
		Expect(out.Addons).To(HaveLen(1))
		Expect(out.Addons[0].ID).To(Equal("fixture"))
	})

	It("lists renewed logins without copying OAuth state or another add-on's bindings", func() {
		ctx := context.Background()
		st, err := connectors.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		app := Application{studioConnStore: st}
		Expect(st.PutBinding(ctx, connectors.Binding{ID: "login", AddonID: "chosen", AuthKind: connectors.AuthOAuth2})).To(Succeed())
		Expect(st.PutBinding(ctx, connectors.Binding{ID: "other", AddonID: "excluded", Token: []byte("unreadable")})).To(Succeed())
		ids := []string{"chosen"}
		result, err := app.PortableBindings(ctx, "export", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Data).To(BeEmpty())
		Expect(result.Omissions).To(ContainElement(ContainSubstring("OAuth")))
		result, err = app.PortableBindings(ctx, "preview", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Blockers).To(BeEmpty())
		_, err = app.PortableBindings(ctx, "export", []string{"excluded"}, nil, nil, nil, "")
		Expect(err).To(HaveOccurred())
	})
	DescribeTable("maps a bot to the new agent and waits for handoff", func(addon string) {
		ctx := context.Background()
		ids := []string{addon}
		platform := &portableTransport{addon: addon, replies: make(chan string, 8)}
		makeApp := func(dir string) *Application {
			st, err := connectors.NewJSON(dir)
			Expect(err).NotTo(HaveOccurred())
			ag, err := agents.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			chats, err := store.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			harness := &studiotest.ToolHarness{Script: func(workspace.Actor, string) []studiotest.ToolStep {
				return []studiotest.ToolStep{{Say: "Answer from the mapped agent"}}
			}}
			svc, err := studio.New(studio.Deps{Store: chats, Agents: ag, Provider: provider.New(), Harness: harness, StateDir: GinkgoT().TempDir()})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(svc.Close(ctx)).To(Succeed()) })
			c, err := studio.NewConnectors(svc, studio.ConnectorOptions{Store: st, Transport: platform, VerifyToken: studio.VerifyTokenWithMe(platform)})
			Expect(err).NotTo(HaveOccurred())
			svc.SetConnectors(c)
			DeferCleanup(c.Close)
			return &Application{studioConnStore: st, studioConnectors: c, studioAgents: ag}
		}
		seal := func(a *Application) *connectors.Sealer {
			key, err := a.studioConnStore.EnsureKey(ctx, connectors.NewKey)
			Expect(err).NotTo(HaveOccurred())
			s, err := connectors.NewSealer(key)
			Expect(err).NotTo(HaveOccurred())
			return s
		}
		source := makeApp(GinkgoT().TempDir())
		plain := []byte("synthetic bot credential")
		sealed, err := seal(source).Seal(connectors.AAD("old", "person"), plain)
		Expect(err).NotTo(HaveOccurred())
		Expect(source.studioConnStore.PutBinding(ctx, connectors.Binding{ID: "old", Owner: "person", Name: "Bot", Kind: addon, AddonID: addon, AgentID: "agent", Token: sealed, Enabled: true, AcceptAny: true, Reply: connectors.ReplyOff})).To(Succeed())
		Expect(source.studioConnStore.SetOffset(ctx, "old", 42)).To(Succeed())
		source.distributed = &DistributedServices{}
		_, err = source.PortableBindings(ctx, "hold", ids, nil, nil, nil, "")
		Expect(err).To(HaveOccurred())
		source.distributed = nil
		_, err = source.PortableBindings(ctx, "hold", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(source.studioConnectors.DeleteConnector(ctx, "person", "old")).To(HaveOccurred())
		Expect(source.studioConnStore.PutBinding(ctx, connectors.Binding{ID: "new", AddonID: addon})).To(HaveOccurred())
		export, err := source.PortableBindings(ctx, "export", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(export.Data).NotTo(BeEmpty())
		_, err = source.PortableBindings(ctx, "release", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(source.studioConnectors.DeleteConnector(ctx, "person", "old")).To(Succeed())
		dir := GinkgoT().TempDir()
		dest := makeApp(dir)
		preview, err := dest.PortableBindings(ctx, "preview", ids, export.Data, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(preview.Users).To(ConsistOf("person"))
		Expect(preview.Agents).To(ConsistOf("agent"))
		Expect(preview.Blockers).NotTo(BeEmpty())
		user := studio.AnonymousPrincipal
		users := map[string]string{"person": "local-owner"}
		mapping := map[string]string{"agent": "new-agent"}
		ag := agents.Agent{ID: "new-agent", Principal: user, Model: "model", Name: "New"}
		Expect(dest.studioAgents.Put(ctx, ag)).To(Succeed())
		_, err = dest.PortableBindings(ctx, "hold", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		for range 2 {
			result, err := dest.PortableBindings(ctx, "restore", ids, export.Data, users, mapping, "restore")
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Paused).To(ConsistOf(addon))
		}
		_, err = dest.PortableBindings(ctx, "release", ids, nil, nil, nil, "")
		Expect(err).NotTo(HaveOccurred())
		raw, err := os.ReadFile(filepath.Join(dir, "connectors.json"))
		Expect(err).NotTo(HaveOccurred())
		tokenJSON, _ := json.Marshal(plain)
		Expect(string(raw)).NotTo(ContainSubstring(string(tokenJSON)))
		dest = makeApp(dir)
		committed, err := dest.PortableBindings(ctx, "committed", ids, nil, nil, nil, "restore")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(committed.Data)).To(Equal("true"))
		_, err = dest.PortableBindings(ctx, "handoff", ids, nil, nil, nil, "restore")
		Expect(err).To(HaveOccurred(), "the destination agent was removed")
		Expect(dest.studioConnStore.AllBindings(ctx)).To(BeEmpty())
		dest.studioConnectors.Sync(ctx)
		Expect(platform.polls.Load()).To(BeZero())
		Expect(dest.studioAgents.Put(ctx, ag)).To(Succeed())
		platform.refused.Store(true)
		refused, err := dest.PortableBindings(ctx, "handoff", ids, nil, nil, nil, "restore")
		Expect(err).NotTo(HaveOccurred())
		Expect(refused.Blockers).To(ContainElement(ContainSubstring("Reauthorize")))
		Expect(refused.Paused).To(ConsistOf(addon))
		Expect(dest.studioConnStore.AllBindings(ctx)).To(BeEmpty())
		platform.refused.Store(false)
		for range 2 {
			_, err = dest.PortableBindings(ctx, "handoff", ids, nil, nil, nil, "restore")
			Expect(err).NotTo(HaveOccurred())
		}
		live, err := dest.studioConnStore.EnabledBindings(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(live).To(HaveLen(1))
		b := live[0]
		Expect(b.ID).NotTo(Equal("old"))
		Expect(b.AgentID).To(Equal("new-agent"))
		Expect(b.Owner).To(Equal(user))
		Expect(seal(dest).Open(connectors.AAD(b.ID, user), b.Token)).To(Equal(plain))
		offset, found, err := dest.studioConnStore.Offset(ctx, b.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(offset).To(Equal(int64(42)))
		dest.studioConnectors.Sync(ctx)
		dest.studioConnectors.Sync(ctx)
		Eventually(platform.replies, 5*time.Second).Should(Receive(Equal("Answer from the mapped agent")))
		Eventually(platform.polls.Load, 5*time.Second).Should(Equal(int32(2)))
		Expect(dest.studioConnectors.HoldBindings(ctx, ids)).To(Succeed())
		dest.studioConnectors.Sync(ctx)
		Expect(platform.polls.Load()).To(Equal(int32(2)))
		dest.studioConnectors.ReleaseBindings()
		dest.studioConnectors.Sync(ctx)
		Eventually(platform.polls.Load, 5*time.Second).Should(Equal(int32(3)))
		Expect(platform.replies).NotTo(Receive())
		preview, err = dest.PortableBindings(ctx, "preview", ids, export.Data, users, mapping, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(preview.Blockers).NotTo(BeEmpty())
	}, Entry("pull", "telegram"), Entry("socket", "slack"))
})
