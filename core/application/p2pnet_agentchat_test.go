//go:build auth

package application

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pagent"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2psharing"
)

// fakeAgents says that agent a1 of account u1 exists.
type fakeAgents struct{}

func (fakeAgents) Agent(_ context.Context, owner, id string) (p2psharing.AgentInfo, error) {
	if owner != "u1" || id != "a1" {
		return p2psharing.AgentInfo{}, errors.New("no such agent")
	}
	return p2psharing.AgentInfo{ID: id, Name: "Writer", Tools: []p2psharing.ToolInfo{}}, nil
}

var _ = Describe("agent chat over P2P", func() {
	ctx := context.Background()

	// dialer opens ProtoAgentChat streams from the host h to the server.
	dialer := func(h *p2pnet.Host, server *p2pRuntime) p2pagent.Dialer {
		return func(ctx context.Context, _ string) (net.Conn, error) {
			return h.Dial(ctx, server.host.ID(), p2pnet.ProtoAgentChat, p2pnet.WithAddrs(server.host.Libp2p().Addrs()...))
		}
	}

	setup := func() (*Application, *p2pRuntime, *p2pnet.Host, *http.Client, p2pagent.Share) {
		a, server := shareServer()
		Expect(server.agentChat).ToNot(BeNil())
		// The sharing center holds the share; the agent host is a fake, as
		// the test app has no agent service.
		c := server.centerOf()
		Expect(c).ToNot(BeNil())
		c.Registry.Register(p2psharing.AgentKind{Host: fakeAgents{}, Srv: server.agentChat})
		Expect(c.Store.Put(ctx, p2psharing.Share{
			ID: "share-1", Kind: p2psharing.KindAgent, Ref: "a1", Owner: "u1", Name: "Writer",
			Audience: p2psharing.Audience{Mode: p2psharing.AudienceAll}, Direction: p2psharing.DirOut,
			Access: p2psharing.AccessInvoke, State: p2psharing.StateActive,
		})).To(Succeed())
		sh := p2pagent.Share{ID: "share-1"}
		server.agentChat.Runner = func(ctx context.Context, _ p2pagent.Share, _ []byte, w p2pagent.ResponseWriter) error {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: hello\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return nil
		}
		h, client := device(server)
		return a, server, h, client, sh
	}

	pair := func(a *Application, server *p2pRuntime, client *http.Client) {
		m, err := a.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", Label: "laptop", Relays: p2papi.RelayChoice{Mode: "none"}})
		Expect(err).ToNot(HaveOccurred())
		status, _ := redeemCode(client, server, codeOf(m.Link))
		Expect(status).To(Equal(http.StatusOK))
	}

	It("refuses a peer that is not paired", func() {
		_, server, h, _, sh := setup()
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, err := p2pagent.List(cctx, dialer(h, server), server.host.ID().String())
		Expect(err).To(HaveOccurred())
		_, err = p2pagent.Chat(cctx, dialer(h, server), server.host.ID().String(), sh.ID, []byte(`{}`))
		Expect(err).To(HaveOccurred())
	})

	It("lets a paired peer list the shares and stream a chat, and cuts it off when it is revoked", func() {
		a, server, h, client, sh := setup()
		pair(a, server, client)
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		peer := server.host.ID().String()

		infos, err := p2pagent.List(cctx, dialer(h, server), peer)
		Expect(err).ToNot(HaveOccurred())
		Expect(infos).To(ConsistOf(p2pagent.Info{ID: sh.ID, Name: "Writer"}))

		body, err := p2pagent.Chat(cctx, dialer(h, server), peer, sh.ID, []byte(`{"messages":[]}`))
		Expect(err).ToNot(HaveOccurred())
		got, err := io.ReadAll(body)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(got)).To(Equal("data: hello\n\ndata: [DONE]\n\n"))
		_ = body.Close()

		By("revoking the device")
		devs, err := a.P2P().ListDevices(ctx, "")
		Expect(err).ToNot(HaveOccurred())
		Expect(devs).To(HaveLen(1))
		Expect(a.P2P().RevokeDevice(ctx, devs[0].ID, "admin")).To(Succeed())
		Eventually(func() error {
			_, err := p2pagent.List(cctx, dialer(h, server), peer)
			return err
		}, 15*time.Second).Should(HaveOccurred())
	})

	It("stops a chat at once when the agent is unshared", func() {
		a, server, h, client, sh := setup()
		pair(a, server, client)
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		peer := server.host.ID().String()
		running := make(chan struct{})
		server.agentChat.Runner = func(ctx context.Context, _ p2pagent.Share, _ []byte, w p2pagent.ResponseWriter) error {
			w.WriteHeader(http.StatusOK)
			close(running)
			<-ctx.Done()
			return ctx.Err()
		}
		body, err := p2pagent.Chat(cctx, dialer(h, server), peer, sh.ID, []byte(`{"messages":[]}`))
		Expect(err).ToNot(HaveOccurred())
		defer body.Close()
		Eventually(running).Should(BeClosed())

		Expect(a.P2PAgentChat().UnshareAgent(ctx, sh.ID)).To(Succeed())
		done := make(chan error, 1)
		go func() { _, err := io.ReadAll(body); done <- err }()
		Eventually(done, 10*time.Second).Should(Receive())

		_, err = p2pagent.Chat(cctx, dialer(h, server), peer, sh.ID, []byte(`{}`))
		Expect(err).To(HaveOccurred())
	})

	It("shares only with paired peers", func() {
		a, _, _, _, _ := setup()
		_, err := a.P2PAgentChat().ShareAgent(ctx, p2papi.ShareAgentRequest{AgentID: "a1", Peers: []string{"12D3KooWNotPaired"}})
		Expect(err).To(MatchError(p2papi.ErrInvalid))
	})

	It("lists and removes the shares", func() {
		a, _, _, _, sh := setup()
		list, err := a.P2PAgentChat().ListAgentShares(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].ID).To(Equal(sh.ID))
		Expect(a.P2PAgentChat().UnshareAgent(ctx, sh.ID)).To(Succeed())
		Expect(a.P2PAgentChat().UnshareAgent(ctx, sh.ID)).To(MatchError(p2papi.ErrNotFound))
	})
})
