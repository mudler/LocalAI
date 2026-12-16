package application

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/config"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2pshare"
)

// Folder shares between paired instances (package p2pshare). The owner side
// serves ProtoFileShare to the paired peers; the client side pulls from
// them. Both exist only in mode share, which has the gate and the pairing.

const (
	// fileShareProbe is how long the "Shared with you" list waits for a peer.
	fileShareProbe = 6 * time.Second
	// fileShareDial is how long a pull waits to reach a peer.
	fileShareDial = 20 * time.Second
)

// startFiles starts the file shares of the runtime: the manager of the shares
// this instance offers, the client of the shares it mounts, and the listener
// of ProtoFileShare. Without a data path there is nowhere to keep them, and
// shares are off.
func (rt *p2pRuntime) startFiles() error {
	app := rt.net.app
	data := app.ApplicationConfig().DataPath
	if data == "" {
		return nil
	}
	dir := filepath.Join(data, "p2p")
	deny := []string{dir}
	if idPath, err := config.ResolveP2PIdentityPath(rt.cfg.IdentityPath, data); err == nil {
		deny = append(deny, idPath)
	}
	mgr, err := p2pshare.NewManager(p2pshare.Options{
		Root: data, StatePath: filepath.Join(dir, "fileshares.json"), Deny: deny,
	})
	if err != nil {
		return fmt.Errorf("p2p: file shares: %w", err)
	}
	rt.files = mgr
	rt.fileClient = p2pshare.NewClient(rt.dialFiles, p2pshare.NewCache(filepath.Join(dir, "fileshare-cache")))

	ln, err := rt.host.Listen(p2pnet.ProtoFileShare, rt.sharer)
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
			go mgr.Serve(rt.ctx, conn, peer.String())
		}
	})
	return nil
}

// sharer reports whether p may open a file share stream: a paired device or
// remote server, not a worker or a split node.
func (rt *p2pRuntime) sharer(p p2pnet.ID) bool {
	rt.peersMu.Lock()
	defer rt.peersMu.Unlock()
	_, ok := rt.sharers[p]
	return ok
}

// dialFiles opens a stream to a paired peer. A bulk stream asks for a path
// without a data limit, as every transfer does.
func (rt *p2pRuntime) dialFiles(ctx context.Context, peer string, bulk bool) (net.Conn, bool, error) {
	id, err := p2pnet.DecodePeerID(peer)
	if err != nil || !rt.paired(id) {
		return nil, false, errors.New("the peer is not paired")
	}
	ctx, cancel := context.WithTimeout(ctx, fileShareDial)
	defer cancel()
	var opts []p2pnet.DialOption
	if bulk {
		opts = append(opts, p2pnet.WithNeed(p2pnet.NeedBulk))
	}
	conn, err := rt.host.Dial(ctx, id, p2pnet.ProtoFileShare, opts...)
	if err != nil {
		if errors.Is(err, p2pnet.ErrPathLimited) {
			return nil, true, p2pshare.ErrRelayed
		}
		return nil, false, err
	}
	// The dial timeout ends with this function; the stream outlives it.
	return conn, rt.host.Path(id).Kind == p2pnet.PathRelayed, nil
}

// p2pFileShares implements the share endpoints and the remote reads of the
// Files routes. It is never routed to another frontend: shares live with the
// host that runs the identity.
type p2pFileShares struct{ n *p2pNet }

// P2PShares returns the folder shares as the HTTP handlers see them.
func (a *Application) P2PShares() *p2pFileShares { return &p2pFileShares{n: a.p2p()} }

var _ p2papi.ShareService = (*p2pFileShares)(nil)

func (s *p2pFileShares) share() (*p2pRuntime, error) {
	rt, mode := s.n.runtime()
	if rt == nil || mode != config.P2PModeShare {
		return nil, &p2papi.ModeError{Mode: string(mode), Need: "share"}
	}
	if rt.files == nil {
		return nil, fmt.Errorf("%w: folder shares need a data path", p2papi.ErrUnavailable)
	}
	return rt, nil
}

// shareError gives the errors of the package the ones of the handlers.
func shareError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, p2pshare.ErrNotFound):
		return fmt.Errorf("%w: share", p2papi.ErrNotFound)
	case errors.Is(err, p2pshare.ErrConflict):
		return fmt.Errorf("%w: a share with that name exists", p2papi.ErrConflict)
	case errors.Is(err, p2pshare.ErrInvalid), errors.Is(err, p2pshare.ErrUnsupported):
		return fmt.Errorf("%w: %s", p2papi.ErrInvalid, err)
	}
	return err
}

func (s *p2pFileShares) ListShares(context.Context) ([]p2pshare.Share, error) {
	rt, err := s.share()
	if err != nil {
		return nil, err
	}
	return rt.files.List(), nil
}

func (s *p2pFileShares) CreateShare(_ context.Context, by string, req p2pshare.CreateRequest) (p2pshare.Share, error) {
	rt, err := s.share()
	if err != nil {
		return p2pshare.Share{}, err
	}
	for _, p := range req.Peers {
		if id, err := p2pnet.DecodePeerID(p); err != nil || !rt.paired(id) {
			return p2pshare.Share{}, fmt.Errorf("%w: %q is not a paired peer", p2papi.ErrInvalid, p)
		}
	}
	sh, err := rt.files.Create(req, by)
	return sh, shareError(err)
}

func (s *p2pFileShares) DeleteShare(_ context.Context, id string) error {
	rt, err := s.share()
	if err != nil {
		return err
	}
	return shareError(rt.files.Delete(id))
}

func (s *p2pFileShares) RemoteShares(ctx context.Context) (p2papi.RemoteShares, error) {
	rt, err := s.share()
	if err != nil {
		return p2papi.RemoteShares{}, err
	}
	labels := map[string]string{}
	if devs, err := rt.pair.ListDevices(ctx); err == nil {
		for _, d := range devs {
			labels[d.PeerID] = d.Label
		}
	}
	mounts := rt.fileClient.Cache().Mounts()
	peers := rt.sharerStrings()
	slices.Sort(peers)
	out := p2papi.RemoteShares{Peers: make([]p2papi.RemotePeer, len(peers)), Mounts: mounts}
	if out.Mounts == nil {
		out.Mounts = []p2pshare.Mount{}
	}
	var wg sync.WaitGroup
	for i, peer := range peers {
		wg.Go(func() {
			rp := p2papi.RemotePeer{PeerID: peer, Name: labels[peer], Shares: []p2papi.RemoteShare{}}
			pctx, cancel := context.WithTimeout(ctx, fileShareProbe)
			defer cancel()
			offered, err := rt.fileClient.Shares(pctx, peer)
			if err != nil {
				rp.Error = "offline"
				if errors.Is(err, p2pshare.ErrRelayed) {
					rp.Error = "relayed"
				}
				out.Peers[i] = rp
				return
			}
			rp.Online = true
			if id, err := p2pnet.DecodePeerID(peer); err == nil {
				rp.Relayed = rt.host.Path(id).Kind == p2pnet.PathRelayed
			}
			for _, o := range offered {
				ref := peer + ":" + o.ID
				_, mounted := rt.fileClient.Cache().Mounted(ref)
				rp.Shares = append(rp.Shares, p2papi.RemoteShare{ID: o.ID, Name: o.Name, Access: o.Access, Mounted: mounted, Ref: ref})
			}
			out.Peers[i] = rp
		})
	}
	wg.Wait()
	return out, nil
}

func (rt *p2pRuntime) sharerStrings() []string {
	rt.peersMu.Lock()
	defer rt.peersMu.Unlock()
	out := make([]string, 0, len(rt.sharers))
	for p := range rt.sharers {
		out = append(out, p.String())
	}
	return out
}

func (s *p2pFileShares) MountRemote(ctx context.Context, peer, share string) (p2pshare.Mount, error) {
	rt, err := s.share()
	if err != nil {
		return p2pshare.Mount{}, err
	}
	id, err := p2pnet.DecodePeerID(peer)
	if err != nil || !rt.paired(id) {
		return p2pshare.Mount{}, fmt.Errorf("%w: not a paired peer", p2papi.ErrInvalid)
	}
	pctx, cancel := context.WithTimeout(ctx, fileShareProbe)
	defer cancel()
	offered, err := rt.fileClient.Shares(pctx, peer)
	if err != nil {
		return p2pshare.Mount{}, fmt.Errorf("%w: the peer did not answer", p2papi.ErrUnavailable)
	}
	i := slices.IndexFunc(offered, func(o p2pshare.Offered) bool { return o.ID == share })
	if i < 0 {
		return p2pshare.Mount{}, fmt.Errorf("%w: the peer does not offer this share", p2papi.ErrNotFound)
	}
	m, err := rt.fileClient.Cache().Mount(p2pshare.Mount{Peer: peer, Share: share, Name: offered[i].Name})
	return m, shareError(err)
}

func (s *p2pFileShares) UnmountRemote(_ context.Context, peer, share string) error {
	rt, err := s.share()
	if err != nil {
		return err
	}
	return shareError(rt.fileClient.Cache().Unmount(peer, share))
}

// mounted resolves the ref of a request to its mount: only a mounted share
// can be read through the Files routes.
func (s *p2pFileShares) mounted(ref string) (*p2pRuntime, p2pshare.Mount, error) {
	rt, err := s.share()
	if err != nil {
		return nil, p2pshare.Mount{}, err
	}
	m, ok := rt.fileClient.Cache().Mounted(ref)
	if !ok {
		return nil, p2pshare.Mount{}, p2pshare.ErrNotFound
	}
	return rt, m, nil
}

// ListRemote lists a folder of a mounted share.
func (s *p2pFileShares) ListRemote(ctx context.Context, ref, dir string) (p2pshare.Listing, error) {
	rt, m, err := s.mounted(ref)
	if err != nil {
		return p2pshare.Listing{}, remoteMountError(err)
	}
	return rt.fileClient.List(ctx, m.Peer, m.Share, dir)
}

// FetchRemote pulls a file of a mounted share into the cache.
func (s *p2pFileShares) FetchRemote(ctx context.Context, ref, file string) (p2pshare.Fetched, error) {
	rt, m, err := s.mounted(ref)
	if err != nil {
		return p2pshare.Fetched{}, remoteMountError(err)
	}
	return rt.fileClient.Fetch(ctx, m.Peer, m.Share, file)
}

// remoteMountError lets a mode error through and turns the rest into the
// errors that the files routes map.
func remoteMountError(err error) error {
	var me *p2papi.ModeError
	if errors.As(err, &me) || errors.Is(err, p2pshare.ErrNotFound) {
		return err
	}
	xlog.Debug("P2P: file shares are not available", "error", err)
	return p2pshare.ErrNotFound
}

// revokeFiles ends the file streams of a peer that left the paired set.
func (rt *p2pRuntime) revokeFiles(p p2pnet.ID) {
	if rt.files != nil {
		rt.files.RevokePeer(p.String())
	}
}
