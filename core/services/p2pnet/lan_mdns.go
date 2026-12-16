package p2pnet

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/zeroconf/v2"
	ma "github.com/multiformats/go-multiaddr"
)

// libp2p's mDNS helper exposes only dnsaddr records. Use the same DNS-SD
// service and resolver for LAN pairing so older peers still find us.
type lanMDNS struct {
	n      *Host
	server *zeroconf.Server
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

const lanCapability = "lan-pair:1"

func lanLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	if len(s) > 64 {
		s = s[:64]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return strings.TrimSpace(s)
}

func (s *lanMDNS) Start() error {
	addrs, err := liveHost{s.n.h}.Network().InterfaceListenAddresses()
	if err != nil {
		return err
	}
	cfg := s.n.lan.cfg
	txt := []string{lanCapability, "name=" + lanLabel(cfg.Name), "version=" + lanLabel(cfg.Version)}
	var ips []string
	for _, a := range addrs {
		if !mdnsSuitable(a) {
			continue
		}
		ip, err := AddrIP(a)
		if err != nil {
			continue
		}
		if !slices.Contains(ips, ip.String()) {
			ips = append(ips, ip.String())
		}
		txt = append(txt, "dnsaddr="+a.String()+"/p2p/"+s.n.ID().String())
	}
	if len(ips) == 0 {
		return errors.New("no interface address for mDNS")
	}
	instance := strings.ToLower(rand.Text())
	// As in libp2p's mDNS service, dnsaddr carries the real port.
	s.server, err = zeroconf.RegisterProxy(instance, mdnsServiceName, "local", 4001, instance, ips, txt, nil)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(s.n.ctx)
	s.cancel = cancel
	s.wg.Go(func() {
		// Browse deduplicates results for the life of a record. Re-query
		// periodically to allow a fresh attempt after a failed session.
		for ctx.Err() == nil {
			query, stop := context.WithTimeout(ctx, time.Minute)
			entries := make(chan *zeroconf.ServiceEntry, 32)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = zeroconf.Browse(query, mdnsServiceName, "local", entries)
			}()
		browse:
			for {
				select {
				case e, open := <-entries:
					if !open {
						break browse
					}
					s.receive(e.Text)
				case <-done:
					break browse
				}
			}
			<-done
			<-query.Done()
			stop()
		}
	})
	return nil
}

func (s *lanMDNS) Close() error {
	if s.cancel != nil {
		s.cancel()
	}
	if s.server != nil {
		s.server.Shutdown()
	}
	s.wg.Wait()
	return nil
}

func (s *lanMDNS) receive(txt []string) {
	var addrs []ma.Multiaddr
	for _, field := range txt {
		if raw, ok := strings.CutPrefix(field, "dnsaddr="); ok {
			if a, err := ma.NewMultiaddr(raw); err == nil && mdnsSuitable(a) {
				addrs = append(addrs, a)
			}
		}
	}
	infos, err := peer.AddrInfosFromP2pAddrs(addrs...)
	if err != nil || len(infos) != 1 {
		return
	}
	mdnsNotifee{n: s.n, capable: slices.Contains(txt, lanCapability)}.HandlePeerFound(infos[0])
}
