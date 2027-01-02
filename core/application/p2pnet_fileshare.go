package application

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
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
		Root: data, StatePath: filepath.Join(dir, "fileshares.json"), Deny: deny, Audience: rt.fileAudience,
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

// p2pFileShares implements the share endpoints and the remote reads of the
// Files routes. It is never routed to another frontend: shares live with the
// host that runs the identity.
type p2pFileShares struct{ n *p2pNet }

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

func (rt *p2pRuntime) sharerStrings() []string {
	rt.peersMu.Lock()
	defer rt.peersMu.Unlock()
	out := make([]string, 0, len(rt.sharers))
	for p := range rt.sharers {
		out = append(out, p.String())
	}
	return out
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
