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
	"path/filepath"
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

// agentShareStore opens the store of the shares on first use.
type agentShareStore struct {
	mu    sync.Mutex
	store p2pagent.Store
}

func (n *p2pNet) agentShareStore() (p2pagent.Store, error) {
	n.agentShares.mu.Lock()
	defer n.agentShares.mu.Unlock()
	if n.agentShares.store != nil {
		return n.agentShares.store, nil
	}
	dir := n.app.ApplicationConfig().DataPath
	if dir == "" {
		return nil, fmt.Errorf("%w: no data path for the shared agents", p2papi.ErrUnavailable)
	}
	st, err := p2pagent.NewStore(filepath.Join(dir, "p2p", "agent-shares.json"))
	if err != nil {
		return nil, err
	}
	n.agentShares.store = st
	return st, nil
}

// startAgentChat serves ProtoAgentChat to the paired peers. A failure is
// logged and leaves the rest of P2P running.
func (rt *p2pRuntime) startAgentChat() {
	store, err := rt.net.agentShareStore()
	if err != nil {
		xlog.Warn("P2P: agent chat is off", "error", err)
		return
	}
	srv := &p2pagent.Server{
		Store:  store,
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
// the caller sends are dropped; the agent has its own.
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

func (s agentChatService) view(sh p2pagent.Share) p2papi.AgentShare {
	return p2papi.AgentShare{
		ID: sh.ID, AgentID: sh.AgentID, Name: sh.Name, Description: sh.Description,
		Peers: slices.Clone(append([]string{}, sh.Peers...)), CreatedAt: sh.CreatedAt,
	}
}

func (s agentChatService) ListAgentShares(ctx context.Context) ([]p2papi.AgentShare, error) {
	if _, err := (p2pService{n: s.n}).share(); err != nil {
		return nil, err
	}
	store, err := s.n.agentShareStore()
	if err != nil {
		return nil, err
	}
	list, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]p2papi.AgentShare, 0, len(list))
	for _, sh := range list {
		out = append(out, s.view(sh))
	}
	return out, nil
}

func (s agentChatService) ShareAgent(ctx context.Context, req p2papi.ShareAgentRequest) (p2papi.AgentShare, error) {
	rt, err := (p2pService{n: s.n}).share()
	if err != nil {
		return p2papi.AgentShare{}, err
	}
	store, err := s.n.agentShareStore()
	if err != nil {
		return p2papi.AgentShare{}, err
	}
	// Only paired peers: the gate that serves the stream is the same.
	for _, ps := range req.Peers {
		p, err := p2pnet.DecodePeerID(ps)
		if err != nil || !rt.agentPeer(p) {
			return p2papi.AgentShare{}, fmt.Errorf("%w: peer %q is not paired", p2papi.ErrInvalid, ps)
		}
	}
	svc := s.n.app.StudioService()
	if svc == nil {
		return p2papi.AgentShare{}, fmt.Errorf("%w: agents are off on this instance", p2papi.ErrUnavailable)
	}
	all, err := svc.AdminAgents(ctx)
	if err != nil {
		return p2papi.AgentShare{}, fmt.Errorf("%w: %v", p2papi.ErrUnavailable, err)
	}
	idx := slices.IndexFunc(all, func(a agents.Agent) bool { return a.ID == req.AgentID })
	if req.AgentID == "" || idx < 0 {
		return p2papi.AgentShare{}, fmt.Errorf("%w: no such agent", p2papi.ErrNotFound)
	}
	ag := all[idx]
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = ag.Name
	}
	desc := req.Description
	if desc == "" {
		desc = ag.Description
	}
	sh, err := store.Put(ctx, p2pagent.Share{AgentID: ag.ID, OwnerID: ag.Principal, Name: name, Description: desc, Peers: req.Peers})
	if err != nil {
		if errors.Is(err, p2pagent.ErrInvalid) {
			return p2papi.AgentShare{}, fmt.Errorf("%w: %s", p2papi.ErrInvalid, err.Error())
		}
		return p2papi.AgentShare{}, err
	}
	// A narrower share ends the chats of the peers it left out.
	if rt.agentChat != nil {
		rt.agentChat.Recheck(ctx)
	}
	return s.view(sh), nil
}

func (s agentChatService) UnshareAgent(ctx context.Context, id string) error {
	rt, err := (p2pService{n: s.n}).share()
	if err != nil {
		return err
	}
	store, err := s.n.agentShareStore()
	if err != nil {
		return err
	}
	if err := store.Delete(ctx, id); err != nil {
		if errors.Is(err, p2pagent.ErrNotFound) {
			return p2papi.ErrNotFound
		}
		return err
	}
	if rt.agentChat != nil {
		rt.agentChat.Revoke(id)
	}
	return nil
}

// dialer opens ProtoAgentChat streams from this host.
func (rt *p2pRuntime) agentDialer() p2pagent.Dialer {
	return func(ctx context.Context, peer string) (net.Conn, error) {
		p, err := p2pnet.DecodePeerID(peer)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, agentChatDialTimeout)
		defer cancel()
		return rt.host.Dial(ctx, p, p2pnet.ProtoAgentChat)
	}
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

func (s agentChatService) RemoteAgents(ctx context.Context) ([]p2papi.RemoteAgent, error) {
	rt, err := (p2pService{n: s.n}).share()
	if err != nil {
		return nil, err
	}
	peers, err := rt.pairedInstances(ctx)
	if err != nil {
		return nil, err
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = []p2papi.RemoteAgent{}
	)
	dial := rt.agentDialer()
	for peer, name := range peers {
		wg.Go(func() {
			lctx, cancel := context.WithTimeout(ctx, agentChatListTimeout)
			defer cancel()
			infos, err := p2pagent.List(lctx, dial, peer)
			if err != nil {
				xlog.Debug("P2P: could not list the agents of a peer", "peer", peer, "error", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, in := range infos {
				out = append(out, p2papi.RemoteAgent{
					ID: peer + ":" + in.ID, PeerID: peer, ShareID: in.ID, Name: in.Name,
					Description: in.Description, Instance: name, Remote: true,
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

func (s agentChatService) ChatRemoteAgent(ctx context.Context, peer, share string, body []byte) (io.ReadCloser, error) {
	rt, err := (p2pService{n: s.n}).share()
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
	return p2pagent.Chat(ctx, rt.agentDialer(), peer, share, body)
}
