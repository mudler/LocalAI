package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/p2pagent"
	"github.com/mudler/LocalAI/core/services/p2pgroups"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
	"github.com/mudler/LocalAI/core/services/p2pshare"
	"github.com/mudler/LocalAI/core/services/p2psharing"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
)

// The sharing center of the runtime (package p2psharing). One store keeps the
// shares of every kind; one listener serves /localai/share/1; the legacy
// streams fileshare/1 and agentchat/1 are aliases that ask the same Center.

const (
	shareDialTimeout = 20 * time.Second
	shareProbe       = 6 * time.Second
)

// centerOf returns the Center of the runtime, nil until it starts.
func (rt *p2pRuntime) centerOf() *p2psharing.Center { return rt.center.Load() }

// startSharing builds the Center, registers the kinds and serves the stream.
// It needs the folder manager and the agent chat server, so it runs after
// them. Without a data path there is nowhere to keep the shares, and the
// center is off.
func (rt *p2pRuntime) startSharing() error {
	app := rt.net.app
	data := app.ApplicationConfig().DataPath
	if data == "" || rt.files == nil {
		return nil
	}
	store, err := p2psharing.NewFileStore(filepath.Join(data, "p2p", "shares.json"))
	if err != nil {
		return fmt.Errorf("p2p: sharing center: %w", err)
	}
	rt.leases = p2psharing.NewLeaseBook()
	reg := p2psharing.NewRegistry()
	reg.Register(p2psharing.FolderKind{Mgr: rt.files})
	reg.Register(p2psharing.CollectionKind{Src: collectionSource{app}})
	reg.Register(p2psharing.AgentKind{Host: agentHost{app}, Srv: rt.agentChat})
	reg.Register(p2psharing.WorkerKind{Host: workerHost{}, Book: rt.leases})
	c := p2psharing.NewCenter(store, reg, rt.shareDirectory())
	rt.shareClient = &p2psharing.Client{Dial: rt.dialShare}
	rt.borrowed = newBorrowBook()
	rt.center.Store(c)
	// The groups service tells the center when an audience changed.
	if g, ok := app.P2PGroups().(*p2pgroups.Service); ok {
		g.OnChange = c.AudienceChanged
	}
	c.Bus.Subscribe(func(p2psharing.Event) {
		// The legacy streams hold their own list of calls: ask them again.
		if rt.files != nil {
			rt.files.Recheck()
		}
		if rt.agentChat != nil {
			rt.agentChat.Recheck(rt.ctx)
		}
	})
	ln, err := rt.host.Listen(p2pnet.ProtoShare, rt.sharer)
	if err != nil {
		return err
	}
	rt.wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			peer, ok := p2pnet.PeerOf(conn)
			if !ok {
				_ = conn.Close()
				continue
			}
			go c.Serve(rt.ctx, conn, peer.String())
		}
	})
	rt.wg.Go(func() {
		<-rt.ctx.Done()
		_ = ln.Close()
		c.Close()
		rt.borrowed.stopAll()
	})
	return nil
}

// shareDirectory tells the Center about the pairing and the groups.
func (rt *p2pRuntime) shareDirectory() p2psharing.Directory {
	app := rt.net.app
	groups := func() *p2pgroups.Service {
		g, _ := app.P2PGroups().(*p2pgroups.Service)
		return g
	}
	return p2psharing.Directory{
		Paired: func(peer string) bool {
			id, err := p2pnet.DecodePeerID(peer)
			return err == nil && rt.sharer(id)
		},
		InGroup: func(ctx context.Context, peer, group string) bool {
			g := groups()
			if g == nil {
				return false
			}
			v, err := g.Get(ctx, group)
			return err == nil && slices.ContainsFunc(v.Members, func(m p2pgroups.MemberView) bool { return m.PeerID == peer && m.Paired })
		},
		Person: func(peer string) string {
			devs, err := rt.pair.ListDevices(context.Background())
			if err != nil {
				return ""
			}
			for _, d := range devs {
				if d.PeerID == peer && d.Status() == p2ppair.DeviceActive {
					return d.OwnerID
				}
			}
			return ""
		},
		Assigned: func(ctx context.Context, peer string, kind p2psharing.Kind, id string) bool {
			g := groups()
			if g == nil {
				return false
			}
			vis, err := g.VisibleTo(ctx, peer)
			return err == nil && slices.ContainsFunc(vis, func(v p2pgroups.VisibleShare) bool {
				return string(v.Kind) == string(kind) && v.ID == id
			})
		},
	}
}

// fileAudience is the audience of the legacy stream fileshare/1: the center
// decides, by the share that holds the folder.
func (rt *p2pRuntime) fileAudience(peer string, s p2pshare.Share) bool {
	c := rt.centerOf()
	if c == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cs, ok := c.ByRef(ctx, p2psharing.KindFolder, s.ID)
	return ok && c.Authorize(ctx, peer, cs, "read") == nil
}

// agentAudience is the same for agentchat/1.
func (rt *p2pRuntime) agentAudience(peer string, s p2pagent.Share) bool {
	c := rt.centerOf()
	if c == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cs, err := c.Get(ctx, s.ID)
	return err == nil && cs.Kind == p2psharing.KindAgent && c.Authorize(ctx, peer, cs, "chat") == nil
}

// dialShare opens a stream of the sharing center to a paired peer.
func (rt *p2pRuntime) dialShare(ctx context.Context, peer string, bulk bool) (net.Conn, error) {
	id, err := p2pnet.DecodePeerID(peer)
	if err != nil || !rt.paired(id) {
		return nil, errors.New("the peer is not paired")
	}
	ctx, cancel := context.WithTimeout(ctx, shareDialTimeout)
	defer cancel()
	var opts []p2pnet.DialOption
	if bulk {
		opts = append(opts, p2pnet.WithNeed(p2pnet.NeedBulk))
	}
	return rt.host.Dial(ctx, id, p2pnet.ProtoShare, opts...)
}

// --- the stores and hosts of the kinds ------------------------------------------

// centerAgentStore shows the agent shares of the center to the agent chat
// server, which serves both agentchat/1 and the calls of the center.
type centerAgentStore struct{ rt *p2pRuntime }

var _ p2pagent.Store = centerAgentStore{}

func (s centerAgentStore) view(c *p2psharing.Center, sh p2psharing.Share) p2pagent.Share {
	p, _ := p2psharing.ParseAgentParams(sh.Params)
	out := p2pagent.Share{ID: sh.ID, AgentID: sh.Ref, OwnerID: sh.Owner, Name: sh.Name, Tools: p.Tools, CreatedAt: sh.CreatedAt}
	if k, ok := c.Registry.Get(p2psharing.KindAgent); ok {
		out.Description = k.Describe(context.Background(), sh).Summary
	}
	return out
}

func (s centerAgentStore) Put(context.Context, p2pagent.Share) (p2pagent.Share, error) {
	return p2pagent.Share{}, fmt.Errorf("%w: agents are shared through the sharing center", p2pagent.ErrInvalid)
}

func (s centerAgentStore) Get(ctx context.Context, id string) (p2pagent.Share, error) {
	c := s.rt.centerOf()
	if c == nil {
		return p2pagent.Share{}, p2pagent.ErrNotFound
	}
	sh, err := c.Get(ctx, id)
	if err != nil || sh.Kind != p2psharing.KindAgent || sh.Direction != p2psharing.DirOut {
		return p2pagent.Share{}, p2pagent.ErrNotFound
	}
	return s.view(c, sh), nil
}

func (s centerAgentStore) List(ctx context.Context) ([]p2pagent.Share, error) {
	c := s.rt.centerOf()
	if c == nil {
		return nil, nil
	}
	all, err := c.List(ctx, p2psharing.DirOut)
	if err != nil {
		return nil, err
	}
	var out []p2pagent.Share
	for _, sh := range all {
		if sh.Kind == p2psharing.KindAgent && sh.State == p2psharing.StateActive {
			out = append(out, s.view(c, sh))
		}
	}
	return out, nil
}

func (s centerAgentStore) Delete(context.Context, string) error {
	return fmt.Errorf("%w: agents are shared through the sharing center", p2pagent.ErrInvalid)
}

// agentHost answers the agent kind about the saved agents of an account, and
// about the tools each can expose.
type agentHost struct{ a *Application }

func (h agentHost) Agent(ctx context.Context, owner, id string) (p2psharing.AgentInfo, error) {
	svc := h.a.StudioService()
	if svc == nil {
		return p2psharing.AgentInfo{}, errors.New("agents are off")
	}
	ag, err := svc.Agent(ctx, owner, id)
	if err != nil {
		return p2psharing.AgentInfo{}, err
	}
	info := p2psharing.AgentInfo{ID: ag.ID, Name: ag.Name, Description: ag.Description, Tools: []p2psharing.ToolInfo{}}
	for _, t := range ag.Addons {
		info.Tools = append(info.Tools, p2psharing.ToolInfo{ID: "addon:" + t, Name: t, Description: "add-on"})
	}
	for _, t := range ag.MCPServers {
		info.Tools = append(info.Tools, p2psharing.ToolInfo{ID: "mcp:" + t, Name: t, Description: "MCP server"})
	}
	for _, t := range ag.Skills {
		info.Tools = append(info.Tools, p2psharing.ToolInfo{ID: "skill:" + t, Name: t, Description: "skill"})
	}
	return info, nil
}

// collectionSource shows the Files collections of an account to the
// collection kind.
type collectionSource struct{ a *Application }

func (c collectionSource) Exists(owner, collection string) bool {
	svc := c.a.CollectionsService()
	if svc == nil {
		return false
	}
	names, err := svc.ListForUser(owner)
	return err == nil && slices.Contains(names, collection)
}

func (c collectionSource) Entries(owner, collection string) ([]string, error) {
	svc := c.a.CollectionsService()
	if svc == nil {
		return nil, errors.New("collections are off")
	}
	return svc.ListEntriesForUser(owner, collection)
}

func (c collectionSource) EntryPath(owner, collection, entry string) (string, error) {
	svc := c.a.CollectionsService()
	if svc == nil {
		return "", errors.New("collections are off")
	}
	return svc.EntryFilePathForUser(owner, collection, entry)
}

// workerHost reports the compute of this machine.
type workerHost struct{}

func (workerHost) Capacity(context.Context) p2psharing.Resources {
	r := p2psharing.Resources{CPUCores: runtime.NumCPU()}
	if v, err := xsysinfo.TotalAvailableVRAM(); err == nil && v > 0 {
		r.GPU, r.VRAMGB = true, int(v>>30)
	}
	if ram, err := xsysinfo.GetSystemRAMInfo(); err == nil && ram != nil {
		r.MemoryGB = int(ram.Total >> 30)
	}
	return r
}

// --- the service of the HTTP handlers -------------------------------------------

// p2pSharing implements the sharing center endpoints, and the remote reads of
// the Files routes through the embedded folder client.
type p2pSharing struct {
	*p2pFileShares
}

var _ p2papi.ShareService = (*p2pSharing)(nil)

// P2PShares returns the sharing center as the HTTP handlers see it.
func (a *Application) P2PShares() *p2pSharing { return &p2pSharing{&p2pFileShares{n: a.p2p()}} }

func (s *p2pSharing) center() (*p2pRuntime, *p2psharing.Center, error) {
	rt, mode := s.n.runtime()
	if rt == nil || mode != config.P2PModeShare {
		return nil, nil, &p2papi.ModeError{Mode: string(mode), Need: "share"}
	}
	c := rt.centerOf()
	if c == nil {
		return nil, nil, fmt.Errorf("%w: sharing needs a data path", p2papi.ErrUnavailable)
	}
	return rt, c, nil
}

// sharingError gives the errors of the package the ones of the handlers.
func sharingError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, p2psharing.ErrNotFound):
		return fmt.Errorf("%w: share", p2papi.ErrNotFound)
	case errors.Is(err, p2psharing.ErrConflict):
		return fmt.Errorf("%w: a share with that name exists", p2papi.ErrConflict)
	case errors.Is(err, p2psharing.ErrInvalid), errors.Is(err, p2psharing.ErrUnsupported):
		return fmt.Errorf("%w: %s", p2papi.ErrInvalid, strings.TrimPrefix(err.Error(), "p2psharing: invalid share: "))
	}
	return err
}

func (s *p2pSharing) ListShares(ctx context.Context) ([]p2psharing.Share, error) {
	_, c, err := s.center()
	if err != nil {
		return nil, err
	}
	return c.List(ctx, p2psharing.DirOut)
}

func (s *p2pSharing) CreateShare(ctx context.Context, by string, req p2papi.CreateShareRequest) (p2psharing.Share, error) {
	rt, c, err := s.center()
	if err != nil {
		return p2psharing.Share{}, err
	}
	sh := p2psharing.Share{Kind: req.Kind, Ref: req.Ref, Name: req.Name, Audience: req.Audience, Access: req.Access, Owner: by}
	if len(req.Params) > 0 {
		sh.Params, _ = json.Marshal(req.Params)
	}
	// An agent runs as its owner: the account that owns the agent, which for
	// the administrator who shares it is the principal of the agent.
	if req.Kind == p2psharing.KindAgent {
		sh.Owner = rt.net.app.shareOwner(ctx, req.Kind, req.Ref, by)
	}
	out, err := c.Create(ctx, by, sh)
	return out, sharingError(err)
}

// shareOwner returns the account whose resource is shared. An agent of the
// administrator's account, or of another account the administrator
// manages, keeps its principal.
func (a *Application) shareOwner(ctx context.Context, kind p2psharing.Kind, ref, by string) string {
	if kind != p2psharing.KindAgent {
		return by
	}
	if svc := a.StudioService(); svc != nil {
		if all, err := svc.AdminAgents(ctx); err == nil {
			for _, ag := range all {
				if ag.ID == ref {
					return ag.Principal
				}
			}
		}
	}
	return by
}

func (s *p2pSharing) UpdateShare(ctx context.Context, id string, patch p2psharing.Patch) (p2psharing.Share, error) {
	_, c, err := s.center()
	if err != nil {
		return p2psharing.Share{}, err
	}
	out, err := c.Update(ctx, id, patch)
	return out, sharingError(err)
}

func (s *p2pSharing) DeleteShare(ctx context.Context, id string) error {
	_, c, err := s.center()
	if err != nil {
		return err
	}
	return sharingError(c.Delete(ctx, id))
}

// labels maps peer IDs to the label of the device.
func (rt *p2pRuntime) labels(ctx context.Context) map[string]string {
	out := map[string]string{}
	if devs, err := rt.pair.ListDevices(ctx); err == nil {
		for _, d := range devs {
			out[d.PeerID] = d.Label
		}
	}
	return out
}

func (s *p2pSharing) Resources(ctx context.Context, by, kind string) (p2papi.Resources, error) {
	rt, c, err := s.center()
	if err != nil {
		return p2papi.Resources{}, err
	}
	app := rt.net.app
	out := p2papi.Resources{Kind: p2psharing.Kind(kind), Options: []p2papi.ResourceOption{}}
	if _, ok := c.Registry.Get(out.Kind); !ok {
		return out, fmt.Errorf("%w: unknown kind %q", p2papi.ErrInvalid, kind)
	}
	existing, _ := c.List(ctx, p2psharing.DirOut)
	shared := map[string]bool{}
	for _, sh := range existing {
		if sh.Kind == out.Kind && sh.State != p2psharing.StateRevoked {
			shared[sh.Ref] = true
		}
	}
	switch out.Kind {
	case p2psharing.KindAgent:
		if svc := app.StudioService(); svc != nil {
			if all, err := svc.AdminAgents(ctx); err == nil {
				host := agentHost{app}
				for _, ag := range all {
					info, err := host.Agent(ctx, ag.Principal, ag.ID)
					if err != nil {
						continue
					}
					out.Options = append(out.Options, p2papi.ResourceOption{Ref: ag.ID, Name: ag.Name, Description: ag.Description, Tools: info.Tools, Shared: shared[ag.ID]})
				}
			}
		}
	case p2psharing.KindCollection:
		if svc := app.CollectionsService(); svc != nil {
			if names, err := svc.ListForUser(by); err == nil {
				for _, n := range names {
					out.Options = append(out.Options, p2papi.ResourceOption{Ref: n, Name: n, Shared: shared[n]})
				}
			}
		}
	case p2psharing.KindWorker:
		have := workerHost{}.Capacity(ctx)
		out.Options = append(out.Options, p2papi.ResourceOption{Ref: "this-machine", Name: "This machine", Resources: &have, Shared: shared["this-machine"]})
	}
	sort.Slice(out.Options, func(i, j int) bool {
		return strings.ToLower(out.Options[i].Name) < strings.ToLower(out.Options[j].Name)
	})
	labels := rt.labels(ctx)
	peers := rt.sharerStrings()
	slices.Sort(peers)
	for _, p := range peers {
		out.Peers = append(out.Peers, p2papi.AudiencePeer{PeerID: p, Name: labels[p]})
	}
	if g, ok := app.P2PGroups().(*p2pgroups.Service); ok {
		if gs, err := g.List(ctx); err == nil {
			for _, gv := range gs {
				out.Groups = append(out.Groups, p2papi.AudienceGroup{ID: gv.ID, Name: gv.Name, Members: len(gv.Members)})
			}
		}
		_ = g
	}
	out.People = app.sharePeople(ctx)
	if out.Peers == nil {
		out.Peers = []p2papi.AudiencePeer{}
	}
	if out.Groups == nil {
		out.Groups = []p2papi.AudienceGroup{}
	}
	return out, nil
}

// sharePeople lists the active local accounts, for an audience of people.
func (a *Application) sharePeople(ctx context.Context) []p2papi.AudiencePerson {
	out := []p2papi.AudiencePerson{}
	db := a.AuthDB()
	if db == nil {
		return out
	}
	var rows []auth.User
	if err := db.WithContext(ctx).Select("id", "name", "email").Where("status = ?", auth.StatusActive).Find(&rows).Error; err != nil {
		return out
	}
	for _, u := range rows {
		n := u.Name
		if n == "" {
			n = u.Email
		}
		out = append(out, p2papi.AudiencePerson{ID: u.ID, Name: n})
	}
	return out
}

func (s *p2pSharing) SharedWithMe(ctx context.Context) (p2papi.SharedWithMe, error) {
	rt, _, err := s.center()
	if err != nil {
		return p2papi.SharedWithMe{}, err
	}
	labels := rt.labels(ctx)
	mounts := rt.fileClient.Cache().Mounts()
	peers := rt.sharerStrings()
	slices.Sort(peers)
	out := p2papi.SharedWithMe{Peers: make([]p2papi.RemotePeer, len(peers)), Mounts: mounts, Lent: rt.borrowed.view()}
	if out.Mounts == nil {
		out.Mounts = []p2pshare.Mount{}
	}
	var wg sync.WaitGroup
	for i, peer := range peers {
		wg.Go(func() {
			rp := p2papi.RemotePeer{PeerID: peer, Name: labels[peer], Shares: []p2papi.RemoteShare{}}
			pctx, cancel := context.WithTimeout(ctx, shareProbe)
			defer cancel()
			cat, err := rt.shareClient.Catalog(pctx, peer)
			if err != nil {
				rp.Error = "offline"
				if errors.Is(err, p2pnet.ErrPathLimited) {
					rp.Error = "relayed"
				}
				out.Peers[i] = rp
				return
			}
			rp.Online = true
			if id, err := p2pnet.DecodePeerID(peer); err == nil {
				rp.Relayed = rt.host.Path(id).Kind == p2pnet.PathRelayed
			}
			for _, e := range cat {
				ref := peer + ":" + e.ID
				_, mounted := rt.fileClient.Cache().Mounted(ref)
				rp.Shares = append(rp.Shares, p2papi.RemoteShare{CatalogEntry: e, Mounted: mounted, Borrowed: rt.borrowed.has(peer, e.ID), Ref: ref})
			}
			out.Peers[i] = rp
		})
	}
	wg.Wait()
	return out, nil
}

func (s *p2pSharing) MountRemote(ctx context.Context, peer, share string) (p2pshare.Mount, error) {
	rt, _, err := s.center()
	if err != nil {
		return p2pshare.Mount{}, err
	}
	id, err := p2pnet.DecodePeerID(peer)
	if err != nil || !rt.paired(id) {
		return p2pshare.Mount{}, fmt.Errorf("%w: not a paired peer", p2papi.ErrInvalid)
	}
	pctx, cancel := context.WithTimeout(ctx, shareProbe)
	defer cancel()
	cat, err := rt.shareClient.Catalog(pctx, peer)
	if err != nil {
		return p2pshare.Mount{}, fmt.Errorf("%w: the peer did not answer", p2papi.ErrUnavailable)
	}
	i := slices.IndexFunc(cat, func(e p2psharing.CatalogEntry) bool {
		return e.ID == share && (e.Kind == p2psharing.KindFolder || e.Kind == p2psharing.KindCollection)
	})
	if i < 0 {
		return p2pshare.Mount{}, fmt.Errorf("%w: the peer does not offer this share", p2papi.ErrNotFound)
	}
	m, err := rt.fileClient.Cache().Mount(p2pshare.Mount{Peer: peer, Share: share, Name: cat[i].Name, Kind: string(cat[i].Kind)})
	return m, shareError(err)
}

func (s *p2pSharing) PurgeCache(_ context.Context, peer, share string) error {
	rt, _, err := s.center()
	if err != nil {
		return err
	}
	if _, ok := rt.fileClient.Cache().Mounted(peer + ":" + share); !ok {
		return fmt.Errorf("%w: mount", p2papi.ErrNotFound)
	}
	return shareError(rt.fileClient.Cache().Purge(peer, share))
}

func (s *p2pSharing) Leases(context.Context) ([]p2psharing.Lease, error) {
	rt, _, err := s.center()
	if err != nil {
		return nil, err
	}
	return rt.leases.List(), nil
}

func (s *p2pSharing) DecideLease(_ context.Context, id, decision string, caps *p2psharing.Caps) error {
	rt, _, err := s.center()
	if err != nil {
		return err
	}
	switch decision {
	case "approve":
		_, err = rt.leases.Approve(id, caps)
	case "deny":
		err = rt.leases.Deny(id)
	case "revoke":
		err = rt.leases.Revoke(id)
	default:
		return fmt.Errorf("%w: decision is approve, deny or revoke", p2papi.ErrInvalid)
	}
	return sharingError(err)
}

// dialFiles is the dial of the pull client: one call of the center on the
// share, of the kind the mount was made with.
func (rt *p2pRuntime) dialFiles(ctx context.Context, peer, share string, bulk bool) (net.Conn, bool, error) {
	c := rt.shareClient
	if c == nil || share == "" {
		return nil, false, errors.New("sharing is off")
	}
	kind := p2psharing.KindFolder
	if m, ok := rt.fileClient.Cache().Mounted(peer + ":" + share); ok && m.Kind == string(p2psharing.KindCollection) {
		kind = p2psharing.KindCollection
	}
	conn, _, err := c.Open(ctx, peer, kind, share, "read", nil, bulk)
	if err != nil {
		if errors.Is(err, p2pnet.ErrPathLimited) {
			return nil, true, p2pshare.ErrRelayed
		}
		var re *p2psharing.RemoteError
		if errors.As(err, &re) && (re.Status == 404 || re.Status == 403) {
			return nil, false, p2pshare.ErrRevoked
		}
		return nil, false, err
	}
	relayed := false
	if id, err := p2pnet.DecodePeerID(peer); err == nil {
		relayed = rt.host.Path(id).Kind == p2pnet.PathRelayed
	}
	return conn, relayed, nil
}

// --- lent workers, the borrower's side --------------------------------------------

// borrowBook keeps the leases this instance holds as a borrower.
type borrowBook struct {
	mu   sync.Mutex
	held map[string]*borrow
}

type borrow struct {
	peer, share, name string
	state             p2psharing.LeaseState
	nodeID            string
	cancel            context.CancelFunc
}

func newBorrowBook() *borrowBook { return &borrowBook{held: map[string]*borrow{}} }

func (b *borrowBook) has(peer, share string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.held[peer+"/"+share]
	return ok
}

func (b *borrowBook) view() []p2papi.LentWorker {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []p2papi.LentWorker{}
	for _, h := range b.held {
		out = append(out, p2papi.LentWorker{Peer: h.peer, Share: h.share, Name: h.name, State: string(h.state), NodeID: h.nodeID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (b *borrowBook) stopAll() {
	b.mu.Lock()
	var cs []context.CancelFunc
	for _, h := range b.held {
		cs = append(cs, h.cancel)
	}
	b.mu.Unlock()
	for _, c := range cs {
		c()
	}
}

// lentNodeName is the name of the node of a lent worker.
func lentNodeName(label, peer string) string {
	if label == "" {
		label = peer[:min(len(peer), 12)]
	}
	return "lent-" + strings.ToLower(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, label))
}

// Label of the node row of a lent worker; the Nodes page shows "lent by".
const LentByLabel = "localai.io/lent-by"

// lentSink registers the node of a lent worker, keeps it alive and removes it
// when the lease ends.
type lentSink struct {
	rt    *p2pRuntime
	b     *borrow
	label string
}

func (l *lentSink) registry() *nodes.NodeRegistry {
	d := l.rt.net.app.Distributed()
	if d == nil {
		return nil
	}
	return d.Registry
}

func (l *lentSink) Register(ctx context.Context, peer, share string, lease p2psharing.Lease) error {
	reg := l.registry()
	l.rt.borrowed.mu.Lock()
	l.b.state = lease.State
	l.rt.borrowed.mu.Unlock()
	if reg == nil {
		// Single-process mode has no node registry: the lease is held, and
		// there is no row to show.
		return nil
	}
	node := &nodes.BackendNode{
		Name: l.b.name, NodeType: nodes.NodeTypeBackend, PeerID: peer,
		TotalVRAM: uint64(lease.Resources.VRAMGB) << 30, TotalRAM: uint64(lease.Resources.MemoryGB) << 30,
		CPULogicalCores: uint64(lease.Resources.CPUCores),
		TunnelTransport: nodes.TunnelP2P,
	}
	if lease.Caps.MaxVRAMGB > 0 {
		node.TotalVRAM = uint64(lease.Caps.MaxVRAMGB) << 30
	}
	// Not approved on its own: the node takes no model until an
	// administrator of this instance approves it, or the tunnel of the lent
	// worker is attached.
	if err := reg.Register(ctx, node, false); err != nil {
		return err
	}
	l.rt.borrowed.mu.Lock()
	l.b.nodeID = node.ID
	l.rt.borrowed.mu.Unlock()
	_ = reg.SetNodeLabel(ctx, node.ID, LentByLabel, l.label)
	return nil
}

func (l *lentSink) Beat(ctx context.Context, _, _ string) {
	reg := l.registry()
	l.rt.borrowed.mu.Lock()
	id := l.b.nodeID
	l.rt.borrowed.mu.Unlock()
	if reg == nil || id == "" {
		return
	}
	if err := reg.Heartbeat(ctx, id, &nodes.HeartbeatUpdate{}); err != nil {
		xlog.Debug("P2P: heartbeat of a lent worker failed", "node", id, "error", err)
	}
}

func (l *lentSink) Drain(ctx context.Context, _, _, reason string) {
	reg := l.registry()
	l.rt.borrowed.mu.Lock()
	id := l.b.nodeID
	l.rt.borrowed.mu.Unlock()
	if reg == nil || id == "" {
		return
	}
	xlog.Info("P2P: a lent worker ends", "node", id, "reason", reason)
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := reg.DrainNode(dctx, id, nodes.DrainOptions{Force: true}); err != nil {
		xlog.Warn("P2P: could not drain a lent worker", "node", id, "error", err)
	}
	if err := reg.Deregister(dctx, id); err != nil {
		xlog.Warn("P2P: could not deregister a lent worker", "node", id, "error", err)
	}
}

func (s *p2pSharing) Borrow(ctx context.Context, peer, share string) error {
	rt, _, err := s.center()
	if err != nil {
		return err
	}
	id, err := p2pnet.DecodePeerID(peer)
	if err != nil || !rt.paired(id) {
		return fmt.Errorf("%w: not a paired peer", p2papi.ErrInvalid)
	}
	pctx, cancel := context.WithTimeout(ctx, shareProbe)
	defer cancel()
	cat, err := rt.shareClient.Catalog(pctx, peer)
	if err != nil {
		return fmt.Errorf("%w: the peer did not answer", p2papi.ErrUnavailable)
	}
	i := slices.IndexFunc(cat, func(e p2psharing.CatalogEntry) bool { return e.ID == share && e.Kind == p2psharing.KindWorker })
	if i < 0 {
		return fmt.Errorf("%w: the peer does not lend this worker", p2papi.ErrNotFound)
	}
	label := rt.labels(ctx)[peer]
	key := peer + "/" + share
	rt.borrowed.mu.Lock()
	if _, ok := rt.borrowed.held[key]; ok {
		rt.borrowed.mu.Unlock()
		return nil
	}
	bctx, bcancel := context.WithCancel(rt.ctx)
	b := &borrow{peer: peer, share: share, name: lentNodeName(label, peer), state: p2psharing.LeasePending, cancel: bcancel}
	rt.borrowed.held[key] = b
	rt.borrowed.mu.Unlock()
	sink := &lentSink{rt: rt, b: b, label: cmpStr(label, peer)}
	rt.wg.Go(func() {
		defer func() {
			bcancel()
			rt.borrowed.mu.Lock()
			delete(rt.borrowed.held, key)
			rt.borrowed.mu.Unlock()
		}()
		err := rt.shareClient.Borrow(bctx, peer, share, sink, func(st p2psharing.LeaseState) {
			rt.borrowed.mu.Lock()
			b.state = st
			rt.borrowed.mu.Unlock()
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			xlog.Info("P2P: the lease of a lent worker ended", "peer", peer, "error", err)
		}
	})
	return nil
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *p2pSharing) Unborrow(_ context.Context, peer, share string) error {
	rt, _, err := s.center()
	if err != nil {
		return err
	}
	rt.borrowed.mu.Lock()
	b, ok := rt.borrowed.held[peer+"/"+share]
	rt.borrowed.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: not borrowed", p2papi.ErrNotFound)
	}
	b.cancel()
	return nil
}
