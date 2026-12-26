package p2pshare_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2pshare"
)

func TestP2PShare(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "P2P file share test suite")
}

// write makes a file of a tree.
func write(root, rel, content string) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	Expect(os.MkdirAll(filepath.Dir(p), 0o755)).To(Succeed())
	Expect(os.WriteFile(p, []byte(content), 0o644)).To(Succeed())
}

// pipeDialer connects a client to a manager over net.Pipe, as peer.
type pipeDialer struct {
	m       *p2pshare.Manager
	peer    string
	offline bool
	relayed bool
	limited bool
	dials   int
}

func (d *pipeDialer) dial(ctx context.Context, peer, _ string, bulk bool) (net.Conn, bool, error) {
	d.dials++
	if d.offline {
		return nil, false, net.ErrClosed
	}
	if d.relayed && bulk && d.limited {
		return nil, true, p2pshare.ErrRelayed
	}
	c, s := net.Pipe()
	go d.m.Serve(ctx, s, d.peer)
	return c, d.relayed, nil
}
