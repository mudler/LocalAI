package p2pshare_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2pshare"
)

var _ = Describe("the file share protocol", func() {
	var (
		root  string
		m     *p2pshare.Manager
		share p2pshare.Share
		d     *pipeDialer
		c     *p2pshare.Client
		ctx   context.Context
		big   []byte
	)

	BeforeEach(func() {
		ctx = context.Background()
		root = GinkgoT().TempDir()
		big = make([]byte, 1<<20+12345)
		_, err := rand.Read(big)
		Expect(err).NotTo(HaveOccurred())
		write(root, "docs/a.txt", "alpha")
		write(root, "docs/sub/b.txt", "beta")
		write(root, "docs/big.bin", string(big))
		write(root, "private/s.txt", "no")
		Expect(os.Symlink(filepath.Join(root, "private"), filepath.Join(root, "docs", "escape"))).To(Succeed())
		m, err = p2pshare.NewManager(p2pshare.Options{Root: root})
		Expect(err).NotTo(HaveOccurred())
		share, err = m.Create(p2pshare.CreateRequest{Name: "Docs", Path: "docs"}, "")
		Expect(err).NotTo(HaveOccurred())
		d = &pipeDialer{m: m, peer: "peerA"}
		c = p2pshare.NewClient(d.dial, p2pshare.NewCache(GinkgoT().TempDir()))
		c.Chunk = 256 << 10
	})

	It("lists the shares offered to the peer, without paths", func() {
		got, err := c.Shares(ctx, "peerA")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]p2pshare.Offered{{ID: share.ID, Name: "Docs", Access: "read"}}))
	})

	It("lists a folder, sorted, without symlinks", func() {
		l, err := c.List(ctx, "peerA", share.ID, "")
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, e := range l.Entries {
			names = append(names, e.Name)
		}
		Expect(names).To(Equal([]string{"a.txt", "big.bin", "sub"}))
		Expect(l.Stale).To(BeFalse())
		sub, err := c.List(ctx, "peerA", share.ID, "/sub")
		Expect(err).NotTo(HaveOccurred())
		Expect(sub.Entries).To(HaveLen(1))
	})

	It("never serves anything outside the share", func() {
		for _, p := range []string{"../private/s.txt", "escape/s.txt", "/../private", "sub/../../private/s.txt"} {
			_, err := c.Fetch(ctx, "peerA", share.ID, p)
			Expect(err).To(HaveOccurred(), p)
		}
		_, err := c.List(ctx, "peerA", share.ID, "escape")
		Expect(err).To(HaveOccurred())
	})

	It("pulls a file in chunks and does not pull it again while it is unchanged", func() {
		f, err := c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).NotTo(HaveOccurred())
		got, err := os.ReadFile(f.Path)
		Expect(err).NotTo(HaveOccurred())
		Expect(bytes.Equal(got, big)).To(BeTrue())
		before := d.dials
		_, err = c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.dials-before).To(Equal(1), "only the stat")
	})

	It("serves no more than a chunk per request", func() {
		conn, _, err := d.dial(ctx, "peerA", "", true)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = conn.Close() }()
		resp := rawRead(conn, p2pshare.Request{Op: p2pshare.OpRead, Share: share.ID, Path: "big.bin", Offset: 10, Length: 100})
		Expect(resp.OK).To(BeTrue())
		Expect(resp.Length).To(Equal(int64(100)))
		body := make([]byte, 100)
		_, err = io.ReadFull(conn, body)
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal(big[10:110]))
	})

	It("resumes a transfer that stopped", func() {
		// The owner goes away after two chunks.
		stop := &stopAfter{pipeDialer: d, n: 3}
		c = p2pshare.NewClient(stop.dial, c.Cache())
		c.Chunk = 256 << 10
		_, err := c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).To(MatchError(p2pshare.ErrOffline))

		// Back: only the rest is read.
		d.dials = 0
		reads := &readCounter{pipeDialer: d}
		c = p2pshare.NewClient(reads.dial, c.Cache())
		c.Chunk = 256 << 10
		f, err := c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).NotTo(HaveOccurred())
		got, err := os.ReadFile(f.Path)
		Expect(err).NotTo(HaveOccurred())
		Expect(bytes.Equal(got, big)).To(BeTrue())
		Expect(reads.bytes).To(BeNumerically("<", int64(len(big))-256<<10))
		Expect(reads.bytes).To(BeNumerically(">", 0))
	})

	It("starts again when the file changed under a partial transfer", func() {
		stop := &stopAfter{pipeDialer: d, n: 3}
		c = p2pshare.NewClient(stop.dial, c.Cache())
		c.Chunk = 256 << 10
		_, err := c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).To(HaveOccurred())

		changed := append([]byte("new"), big...)
		Expect(os.WriteFile(filepath.Join(root, "docs", "big.bin"), changed, 0o644)).To(Succeed())
		c = p2pshare.NewClient(d.dial, c.Cache())
		c.Chunk = 256 << 10
		f, err := c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).NotTo(HaveOccurred())
		got, _ := os.ReadFile(f.Path)
		Expect(bytes.Equal(got, changed)).To(BeTrue())
	})

	It("answers from the cache, marked stale, when the owner is offline", func() {
		_, err := c.List(ctx, "peerA", share.ID, "")
		Expect(err).NotTo(HaveOccurred())
		_, err = c.Fetch(ctx, "peerA", share.ID, "a.txt")
		Expect(err).NotTo(HaveOccurred())

		d.offline = true
		l, err := c.List(ctx, "peerA", share.ID, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(l.Stale).To(BeTrue())
		Expect(l.Entries).NotTo(BeEmpty())
		f, err := c.Fetch(ctx, "peerA", share.ID, "a.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(f.Stale).To(BeTrue())
		got, _ := os.ReadFile(f.Path)
		Expect(string(got)).To(Equal("alpha"))

		_, err = c.List(ctx, "peerA", share.ID, "sub")
		Expect(err).To(MatchError(p2pshare.ErrOffline))
		_, err = c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).To(MatchError(p2pshare.ErrOffline))
	})

	It("tells the client that bulk transfer needs a direct connection on a relayed path", func() {
		d.relayed, d.limited = true, true
		l, err := c.List(ctx, "peerA", share.ID, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(l.Relayed).To(BeTrue())
		_, err = c.Fetch(ctx, "peerA", share.ID, "big.bin")
		Expect(err).To(MatchError(p2pshare.ErrRelayed))
	})

	Describe("revocation", func() {
		It("refuses a share that is deleted, and the client drops the mount and the cache", func() {
			_, err := c.Cache().Mount(p2pshare.Mount{Peer: "peerA", Share: share.ID, Name: "Docs"})
			Expect(err).NotTo(HaveOccurred())
			_, err = c.Fetch(ctx, "peerA", share.ID, "a.txt")
			Expect(err).NotTo(HaveOccurred())

			Expect(m.Delete(share.ID)).To(Succeed())

			d.offline = false
			_, err = c.List(ctx, "peerA", share.ID, "")
			Expect(err).To(MatchError(p2pshare.ErrRevoked))
			Expect(c.Cache().Mounts()).To(BeEmpty())
			_, _, cached := c.Cache().Cached("peerA", share.ID, "a.txt")
			Expect(cached).To(BeFalse())
			// Offline afterwards: nothing is left to serve.
			d.offline = true
			_, err = c.List(ctx, "peerA", share.ID, "")
			Expect(err).To(MatchError(p2pshare.ErrOffline))
		})

		It("does not offer a share to a peer outside its list", func() {
			other, err := m.Create(p2pshare.CreateRequest{Name: "Mine", Path: "docs", Peers: []string{"peerB"}}, "")
			Expect(err).NotTo(HaveOccurred())
			_, err = c.List(ctx, "peerA", other.ID, "")
			Expect(err).To(MatchError(p2pshare.ErrRevoked))
		})

		It("closes a stream that is serving a deleted share", func() {
			conn, _, err := d.dial(ctx, "peerA", "", true)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = conn.Close() }()
			resp := rawRead(conn, p2pshare.Request{Op: p2pshare.OpRead, Share: share.ID, Path: "big.bin", Length: 1 << 20})
			Expect(resp.OK).To(BeTrue())
			// The owner is blocked on the body, which nobody reads.
			Expect(m.Delete(share.ID)).To(Succeed())
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, err := io.Copy(io.Discard, conn)
			Expect(err == nil || err == io.EOF || err == io.ErrClosedPipe).To(BeTrue())
			Expect(n).To(BeNumerically("<", int64(1<<20)))
		})

		It("closes the streams of a peer that is unpaired", func() {
			conn, _, err := d.dial(ctx, "peerA", "", true)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = conn.Close() }()
			rawRead(conn, p2pshare.Request{Op: p2pshare.OpRead, Share: share.ID, Path: "big.bin", Length: 1 << 20})
			m.RevokePeer("peerA")
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, _ := io.Copy(io.Discard, conn)
			Expect(n).To(BeNumerically("<", int64(1<<20)))
		})
	})
})

// rawRead sends a request and returns the header of the answer.
func rawRead(conn net.Conn, req p2pshare.Request) p2pshare.Response {
	GinkgoHelper()
	Expect(p2pshare.WriteFrameForTest(conn, req)).To(Succeed())
	var resp p2pshare.Response
	Expect(p2pshare.ReadFrameForTest(conn, &resp)).To(Succeed())
	return resp
}

// stopAfter fails every dial after n.
type stopAfter struct {
	*pipeDialer
	n, seen int
}

func (s *stopAfter) dial(ctx context.Context, peer, _ string, bulk bool) (net.Conn, bool, error) {
	s.seen++
	if s.seen > s.n {
		return nil, false, net.ErrClosed
	}
	return s.pipeDialer.dial(ctx, peer, "", bulk)
}

// readCounter counts the bytes of the read requests.
type readCounter struct {
	*pipeDialer
	bytes int64
}

func (r *readCounter) dial(ctx context.Context, peer, _ string, bulk bool) (net.Conn, bool, error) {
	conn, rel, err := r.pipeDialer.dial(ctx, peer, "", bulk)
	if err != nil || !bulk {
		return conn, rel, err
	}
	return &countConn{Conn: conn, n: &r.bytes}, rel, nil
}

type countConn struct {
	net.Conn
	n *int64
}

func (c *countConn) Read(p []byte) (int, error) {
	k, err := c.Conn.Read(p)
	*c.n += int64(k)
	return k, err
}
