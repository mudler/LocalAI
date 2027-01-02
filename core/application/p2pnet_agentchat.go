package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/auth"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pagent"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
	"github.com/mudler/LocalAI/core/services/p2psharing"
	"github.com/mudler/LocalAI/core/services/studio/agents"
)

// Cross-instance agent chat. The owner instance shares a saved agent with its
// paired peers (the shares are kept in agent-shares.json under the p2p
// directory of the data path); a paired peer lists them and chats with one over
// p2pnet.ProtoAgentChat. The chat runs on the owner, as the account that owns
// the agent, through the chat route in memory, so the route's feature gate,
// model allowlist and quota apply. No API key crosses the wire: the peer's
// identity is its paired peer ID, and a device that is revoked stops at once.

// agentChatURL is the chat route as the in-process transport serves it.
const agentChatURL = "http://studio.invalid/v1/chat/completions"

const (
	agentChatListTimeout = 8 * time.Second
	agentChatDialTimeout = 20 * time.Second
	agentChatErrorBytes  = 4 << 10
)

// startAgentChat serves ProtoAgentChat to the paired peers. A failure is
// logged and leaves the rest of P2P running.
func (rt *p2pRuntime) startAgentChat() {
	srv := &p2pagent.Server{
		Store:  centerAgentStore{rt},
		Allow:  rt.agentAudience,
		Runner: rt.net.app.runSharedAgent,
		Paired: func(peer string) bool {
			p, err := p2pnet.DecodePeerID(peer)
			return err == nil && rt.agentPeer(p)
		},
	}
	ln, err := rt.host.Listen(p2pnet.ProtoAgentChat, rt.agentPeer)
	if err != nil {
		xlog.Warn("P2P: agent chat is off", "error", err)
		return
	}
	rt.agentChat = srv
	rt.wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			p, ok := p2pnet.PeerOf(conn)
			if !ok {
				_ = conn.Close()
				continue
			}
			go srv.ServeConn(rt.ctx, conn, p.String())
		}
	})
	rt.wg.Go(func() {
		<-rt.ctx.Done()
		_ = ln.Close()
	})
}

// agentPeer says whether p may use the shared agents: a paired peer that is
// not a worker.
func (rt *p2pRuntime) agentPeer(p p2pnet.ID) bool { return rt.paired(p) && !rt.worker(p) }

// revokeAgentChats stops the chats of peers that are not paired any more.
func (rt *p2pRuntime) revokeAgentChats(gone []p2pnet.ID) {
	if rt.agentChat == nil {
		return
	}
	for _, p := range gone {
		rt.agentChat.RevokePeer(p.String())
	}
}

// runSharedAgent runs one chat of a shared agent on this instance: the model
// and the instructions of the agent, the messages of the caller. The tools
// the caller sends are dropped. A share that names tools of the agent runs
// the turn as a chat of the agent, so those tools execute here (see
// runSharedAgentTools); a share that names none is a plain model call.
func (a *Application) runSharedAgent(ctx context.Context, sh p2pagent.Share, body []byte, w p2pagent.ResponseWriter) error {
	svc := a.StudioService()
	if svc == nil || a.studioProvider == nil {
		w.Fail(http.StatusServiceUnavailable, "agents are off on this instance")
		return nil
	}
	ag, err := svc.Agent(ctx, sh.OwnerID, sh.AgentID)
	if err != nil {
		w.Fail(http.StatusNotFound, "no such shared agent")
		return nil
	}
	if len(sh.Tools) > 0 {
		return a.runSharedAgentTools(ctx, sh, body, w)
	}
	req, status, msg := agentChatRequest(ag, body)
	if status != 0 {
		w.Fail(status, msg)
		return nil
	}
	if lookup := a.studioUsers(); lookup != nil {
		u, err := lookup(ctx, sh.OwnerID)
		if err != nil || u == nil {
			w.Fail(http.StatusForbidden, "the owner of this agent is not an active account")
			return nil
		}
		ctx = auth.WithInternalUser(ctx, u)
	}
	ctx = auth.WithoutServerTools(ctx)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, agentChatURL, bytes.NewReader(req))
	if err != nil {
		return err
	}
	hr.Header.Set("Content-Type", "application/json")
	resp, err := a.studioProvider.Transport().RoundTrip(hr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, agentChatErrorBytes))
		w.Fail(resp.StatusCode, upstreamMessage(b, resp.Status))
		return nil
	}
	w.WriteHeader(http.StatusOK)
	_, err = io.Copy(w, resp.Body)
	return err
}

// upstreamMessage reads the message of an error body of the chat route.
func upstreamMessage(b []byte, fallback string) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return fallback
}

// agentChatRequest builds the request the chat route gets: streaming, the
// agent's model when it has one, its instructions as the system message, and
// the messages of the caller with their own system messages and tools left
// out. A nonzero status is a refusal.
func agentChatRequest(ag agents.Agent, body []byte) ([]byte, int, string) {
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, http.StatusBadRequest, "the request is not a JSON object"
	}
	for _, k := range []string{"tools", "tool_choice", "functions", "function_call", "user", "metadata"} {
		delete(req, k)
	}
	var in []map[string]json.RawMessage
	if raw, ok := req["messages"]; !ok || json.Unmarshal(raw, &in) != nil || len(in) == 0 {
		return nil, http.StatusBadRequest, "the request has no messages"
	}
	msgs := make([]map[string]json.RawMessage, 0, len(in)+1)
	if strings.TrimSpace(ag.Instructions) != "" {
		sys, _ := json.Marshal(ag.Instructions)
		role, _ := json.Marshal("system")
		msgs = append(msgs, map[string]json.RawMessage{"role": role, "content": sys})
	}
	kept := 0
	for _, m := range in {
		var role string
		_ = json.Unmarshal(m["role"], &role)
		if role == "system" || role == "developer" || role == "tool" {
			continue
		}
		msgs = append(msgs, m)
		kept++
	}
	if kept == 0 {
		return nil, http.StatusBadRequest, "the request has no user message"
	}
	req["messages"], _ = json.Marshal(msgs)
	if ag.Model != "" {
		req["model"], _ = json.Marshal(ag.Model)
	}
	var model string
	_ = json.Unmarshal(req["model"], &model)
	if model == "" {
		return nil, http.StatusBadRequest, "this agent has no model: send one"
	}
	req["stream"] = json.RawMessage("true")
	out, err := json.Marshal(req)
	if err != nil {
		return nil, http.StatusBadRequest, "the request cannot be encoded"
	}
	return out, 0, ""
}

// P2PAgentChat returns the service of the cross-instance agent chat.
func (a *Application) P2PAgentChat() p2papi.AgentChatService { return agentChatService{n: a.p2p()} }

type agentChatService struct{ n *p2pNet }

var _ p2papi.AgentChatService = agentChatService{}

func (s agentChatService) view(sh p2psharing.Share, desc string) p2papi.AgentShare {
	peers := []string{}
	if sh.Audience.Mode == p2psharing.AudiencePeers {
		peers = slices.Clone(sh.Audience.Peers)
	}
	return p2papi.AgentShare{
		ID: sh.ID, AgentID: sh.Ref, Name: sh.Name, Description: desc, Peers: peers, CreatedAt: sh.CreatedAt,
	}
}

func (s agentChatService) center() (*p2pRuntime, *p2psharing.Center, error) {
	rt, err := (p2pService{n: s.n}).share()
	if err != nil {
		return nil, nil, err
	}
	c := rt.centerOf()
	if c == nil {
		return nil, nil, fmt.Errorf("%w: no data path for the shared agents", p2papi.ErrUnavailable)
	}
	return rt, c, nil
}

func (s agentChatService) desc(ctx context.Context, c *p2psharing.Center, sh p2psharing.Share) string {
	if k, ok := c.Registry.Get(p2psharing.KindAgent); ok {
		return k.Describe(ctx, sh).Summary
	}
	return ""
}

// ListAgentShares lists the agent shares of the sharing center.
func (s agentChatService) ListAgentShares(ctx context.Context) ([]p2papi.AgentShare, error) {
	_, c, err := s.center()
	if err != nil {
		return nil, err
	}
	all, err := c.List(ctx, p2psharing.DirOut)
	if err != nil {
		return nil, err
	}
	out := []p2papi.AgentShare{}
	for _, sh := range all {
		if sh.Kind == p2psharing.KindAgent && sh.State != p2psharing.StateRevoked {
			out = append(out, s.view(sh, s.desc(ctx, c, sh)))
		}
	}
	return out, nil
}

// ShareAgent shares an agent with the peers named, or with every paired peer.
// Sharing it again replaces its audience. It exposes no tool: tools are chosen
// in the sharing center.
func (s agentChatService) ShareAgent(ctx context.Context, req p2papi.ShareAgentRequest) (p2papi.AgentShare, error) {
	rt, c, err := s.center()
	if err != nil {
		return p2papi.AgentShare{}, err
	}
	aud := p2psharing.Audience{Mode: p2psharing.AudienceAll}
	if len(req.Peers) > 0 {
		aud = p2psharing.Audience{Mode: p2psharing.AudiencePeers, Peers: req.Peers}
	}
	owner := rt.net.app.shareOwner(ctx, p2psharing.KindAgent, req.AgentID, "")
	all, _ := c.List(ctx, p2psharing.DirOut)
	for _, sh := range all {
		if sh.Kind == p2psharing.KindAgent && sh.Ref == req.AgentID && sh.Owner == owner && sh.State != p2psharing.StateRevoked {
			up, err := c.Update(ctx, sh.ID, p2psharing.Patch{Audience: &aud})
			if err != nil {
				return p2papi.AgentShare{}, sharingError(err)
			}
			return s.view(up, s.desc(ctx, c, up)), nil
		}
	}
	sh, err := c.Create(ctx, owner, p2psharing.Share{Kind: p2psharing.KindAgent, Ref: req.AgentID, Name: req.Name, Audience: aud, Owner: owner})
	if err != nil {
		return p2papi.AgentShare{}, sharingError(err)
	}
	return s.view(sh, s.desc(ctx, c, sh)), nil
}

// UnshareAgent revokes an agent share and stops its running chats.
func (s agentChatService) UnshareAgent(ctx context.Context, id string) error {
	_, c, err := s.center()
	if err != nil {
		return err
	}
	if sh, err := c.Get(ctx, id); err != nil || sh.Kind != p2psharing.KindAgent {
		return p2papi.ErrNotFound
	}
	return sharingError(c.Delete(ctx, id))
}

// pairedInstances returns the paired peers of this instance by peer ID, with
// the name each has.
func (rt *p2pRuntime) pairedInstances(ctx context.Context) (map[string]string, error) {
	devices, err := rt.pair.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, d := range devices {
		if d.Status() != p2ppair.DeviceActive || d.Kind != p2ppair.KindDevice {
			continue
		}
		if p, err := p2pnet.DecodePeerID(d.PeerID); err != nil || !rt.agentPeer(p) {
			continue
		}
		name := d.Label
		if name == "" {
			name = d.PeerID
		}
		out[d.PeerID] = name
	}
	return out, nil
}

// RemoteAgents lists the agents that paired peers share, from their catalogs.
func (s agentChatService) RemoteAgents(ctx context.Context) ([]p2papi.RemoteAgent, error) {
	rt, c, err := s.center()
	if err != nil {
		// Remote agents are extra: with P2P off or not sharing there are none,
		// which is an empty list and not a 409 the Agents page has to log.
		var me *p2papi.ModeError
		if errors.As(err, &me) {
			return []p2papi.RemoteAgent{}, nil
		}
		return nil, err
	}
	_ = c
	peers, err := rt.pairedInstances(ctx)
	if err != nil {
		return nil, err
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = []p2papi.RemoteAgent{}
	)
	for peer, name := range peers {
		wg.Go(func() {
			lctx, cancel := context.WithTimeout(ctx, agentChatListTimeout)
			defer cancel()
			cat, err := rt.shareClient.Catalog(lctx, peer)
			if err != nil {
				xlog.Debug("P2P: could not list the agents of a peer", "peer", peer, "error", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, e := range cat {
				if e.Kind != p2psharing.KindAgent {
					continue
				}
				out = append(out, p2papi.RemoteAgent{
					ID: peer + ":" + e.ID, PeerID: peer, ShareID: e.ID, Name: e.Name,
					Description: e.Summary, Instance: name, Remote: true,
				})
			}
		})
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Instance != out[j].Instance {
			return out[i].Instance < out[j].Instance
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ChatRemoteAgent opens the chat call of a shared agent of a peer and
// streams the answer.
func (s agentChatService) ChatRemoteAgent(ctx context.Context, peer, share string, body []byte) (io.ReadCloser, error) {
	rt, _, err := s.center()
	if err != nil {
		return nil, err
	}
	peers, err := rt.pairedInstances(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := peers[peer]; !ok {
		return nil, fmt.Errorf("%w: this peer is not paired", p2papi.ErrForbidden)
	}
	dial := func(ctx context.Context, peer string) (net.Conn, error) {
		conn, _, err := rt.shareClient.Open(ctx, peer, p2psharing.KindAgent, share, "chat", nil, false)
		return conn, err
	}
	return p2pagent.Chat(ctx, dial, peer, share, body)
}
