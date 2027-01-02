package p2psharing_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2psharing"
)

// echoKind serves "echo" (read): it writes the call's params and then holds
// the stream until the call is cancelled. "run" needs invoke.
type echoKind struct {
	mu      sync.Mutex
	served  int
	revoked []string
	hidden  bool
	stopped chan struct{}
}

func (k *echoKind) Kind() p2psharing.Kind { return p2psharing.KindFolder }
func (k *echoKind) Validate(_ context.Context, s *p2psharing.Share) error {
	if s.Ref == "" {
		return errors.New("p2psharing: invalid share: no ref")
	}
	if s.Access == "" {
		s.Access = p2psharing.AccessRead
	}
	return nil
}
func (k *echoKind) Visible(context.Context, p2psharing.Share) bool { return !k.hidden }
func (k *echoKind) Describe(context.Context, p2psharing.Share) p2psharing.Description {
	return p2psharing.Description{Ops: []p2psharing.OpSpec{
		{Name: "echo", Access: p2psharing.AccessRead}, {Name: "run", Access: p2psharing.AccessInvoke},
	}}
}
func (k *echoKind) Serve(ctx context.Context, c *p2psharing.Call) error {
	k.mu.Lock()
	k.served++
	k.mu.Unlock()
	_, _ = c.Conn.Write([]byte("hello\n"))
	<-ctx.Done()
	if k.stopped != nil {
		close(k.stopped)
	}
	return ctx.Err()
}
func (k *echoKind) Revoke(_ context.Context, s p2psharing.Share) {
	k.mu.Lock()
	k.revoked = append(k.revoked, s.ID)
	k.mu.Unlock()
}

var _ = Describe("Center", func() {
	var (
		ctx    context.Context
		kind   *echoKind
		center *p2psharing.Center
		paired map[string]bool
		groups map[string][]string
	)
	BeforeEach(func() {
		ctx = context.Background()
		kind = &echoKind{}
		paired = map[string]bool{"alice": true, "bob": true, "carol": true}
		groups = map[string][]string{"family": {"bob"}}
		st, err := p2psharing.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		reg := p2psharing.NewRegistry()
		reg.Register(kind)
		center = p2psharing.NewCenter(st, reg, p2psharing.Directory{
			Paired: func(p string) bool { return paired[p] },
			InGroup: func(_ context.Context, p, g string) bool {
				for _, m := range groups[g] {
					if m == p {
						return true
					}
				}
				return false
			},
			Person: func(p string) string {
				if p == "carol" {
					return "user-1"
				}
				return ""
			},
		})
		DeferCleanup(center.Close)
	})

	mk := func(name string, a p2psharing.Audience, acc p2psharing.Access) p2psharing.Share {
		s, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "docs", Name: name, Audience: a, Access: acc})
		Expect(err).NotTo(HaveOccurred())
		return s
	}
	names := func(peer string) []string {
		cat, err := center.Catalog(ctx, peer)
		Expect(err).NotTo(HaveOccurred())
		out := []string{}
		for _, e := range cat {
			out = append(out, e.Name)
		}
		return out
	}

	Describe("audience", func() {
		It("offers a share to every paired peer, and to nobody else", func() {
			mk("all", p2psharing.Audience{Mode: p2psharing.AudienceAll}, "")
			Expect(names("alice")).To(Equal([]string{"all"}))
			Expect(names("mallory")).To(BeEmpty())
		})
		It("narrows to peers, groups and people", func() {
			mk("peers", p2psharing.Audience{Mode: p2psharing.AudiencePeers, Peers: []string{"alice"}}, "")
			mk("grp", p2psharing.Audience{Mode: p2psharing.AudienceGroups, Groups: []string{"family"}}, "")
			mk("ppl", p2psharing.Audience{Mode: p2psharing.AudiencePeople, People: []string{"user-1"}}, "")
			Expect(names("alice")).To(Equal([]string{"peers"}))
			Expect(names("bob")).To(Equal([]string{"grp"}))
			Expect(names("carol")).To(Equal([]string{"ppl"}))
		})
		It("refuses an empty or unpaired audience", func() {
			_, err := center.Create(ctx, "a", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "x", Name: "n", Audience: p2psharing.Audience{Mode: p2psharing.AudiencePeers}})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			_, err = center.Create(ctx, "a", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "x", Name: "n", Audience: p2psharing.Audience{Mode: p2psharing.AudiencePeers, Peers: []string{"nobody"}}})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
		})
		It("refuses a second share with the same name", func() {
			mk("same", p2psharing.Audience{}, "")
			_, err := center.Create(ctx, "a", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "x", Name: "SAME"})
			Expect(errors.Is(err, p2psharing.ErrConflict)).To(BeTrue())
		})
	})

	Describe("Authorize", func() {
		It("checks the access of the operation", func() {
			s := mk("ro", p2psharing.Audience{}, p2psharing.AccessRead)
			Expect(center.Authorize(ctx, "alice", s, "echo")).To(Succeed())
			Expect(errors.Is(center.Authorize(ctx, "alice", s, "run"), p2psharing.ErrForbidden)).To(BeTrue())
			Expect(errors.Is(center.Authorize(ctx, "alice", s, "nope"), p2psharing.ErrUnsupported)).To(BeTrue())
			s2 := mk("rw", p2psharing.Audience{}, p2psharing.AccessInvoke)
			Expect(center.Authorize(ctx, "alice", s2, "run")).To(Succeed())
		})
		It("reads pairing first and hides a share outside the audience", func() {
			s := mk("p", p2psharing.Audience{Mode: p2psharing.AudiencePeers, Peers: []string{"alice"}}, "")
			Expect(errors.Is(center.Authorize(ctx, "mallory", s, "echo"), p2psharing.ErrForbidden)).To(BeTrue())
			Expect(errors.Is(center.Authorize(ctx, "bob", s, "echo"), p2psharing.ErrNotFound)).To(BeTrue())
		})
		It("does not offer a paused share or one whose resource went", func() {
			s := mk("x", p2psharing.Audience{}, "")
			paused := p2psharing.StatePaused
			_, err := center.Update(ctx, s.ID, p2psharing.Patch{State: &paused})
			Expect(err).NotTo(HaveOccurred())
			Expect(names("alice")).To(BeEmpty())
			active := p2psharing.StateActive
			_, err = center.Update(ctx, s.ID, p2psharing.Patch{State: &active})
			Expect(err).NotTo(HaveOccurred())
			kind.hidden = true
			Expect(names("alice")).To(BeEmpty())
		})
	})

	Describe("the stream", func() {
		dial := func() *p2psharing.Client {
			return &p2psharing.Client{Dial: func(_ context.Context, peer string, _ bool) (net.Conn, error) {
				a, b := net.Pipe()
				go center.Serve(ctx, b, peer)
				return a, nil
			}}
		}
		It("lists the catalog and refuses an unpaired peer", func() {
			mk("docs", p2psharing.Audience{}, "")
			cat, err := dial().Catalog(ctx, "alice")
			Expect(err).NotTo(HaveOccurred())
			Expect(cat).To(HaveLen(1))
			Expect(cat[0].Ops).To(HaveLen(2))
			_, err = dial().Catalog(ctx, "mallory")
			var re *p2psharing.RemoteError
			Expect(errors.As(err, &re)).To(BeTrue())
			Expect(re.Status).To(Equal(403))
		})
		It("opens a call and ends it when the share is deleted", func() {
			kind.stopped = make(chan struct{})
			s := mk("docs", p2psharing.Audience{}, "")
			conn, h, err := dial().Open(ctx, "alice", p2psharing.KindFolder, s.ID, "echo", nil, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(h.Call).NotTo(BeEmpty())
			buf := make([]byte, 6)
			_, err = conn.Read(buf)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(buf)).To(Equal("hello\n"))
			Expect(center.Delete(ctx, s.ID)).To(Succeed())
			Eventually(kind.stopped).Should(BeClosed())
			Expect(kind.revoked).To(ContainElement(s.ID))
			_ = conn.Close()
		})
		It("ends a call when the audience drops the peer", func() {
			kind.stopped = make(chan struct{})
			s := mk("g", p2psharing.Audience{Mode: p2psharing.AudienceGroups, Groups: []string{"family"}}, "")
			conn, _, err := dial().Open(ctx, "bob", p2psharing.KindFolder, s.ID, "echo", nil, false)
			Expect(err).NotTo(HaveOccurred())
			_, _ = conn.Read(make([]byte, 6))
			groups["family"] = nil
			center.AudienceChanged()
			Eventually(kind.stopped).Should(BeClosed())
			_ = conn.Close()
		})
		It("ends the calls of a peer that is unpaired", func() {
			kind.stopped = make(chan struct{})
			s := mk("d", p2psharing.Audience{}, "")
			conn, _, err := dial().Open(ctx, "alice", p2psharing.KindFolder, s.ID, "echo", nil, false)
			Expect(err).NotTo(HaveOccurred())
			_, _ = conn.Read(make([]byte, 6))
			paired["alice"] = false
			center.RevokePeer("alice")
			Eventually(kind.stopped, 2*time.Second).Should(BeClosed())
			_ = conn.Close()
		})
		It("cancels a call by its ID from another stream, for its own peer only", func() {
			kind.stopped = make(chan struct{})
			s := mk("c", p2psharing.Audience{}, "")
			conn, h, err := dial().Open(ctx, "alice", p2psharing.KindFolder, s.ID, "echo", nil, false)
			Expect(err).NotTo(HaveOccurred())
			_, _ = conn.Read(make([]byte, 6))
			Expect(dial().Cancel(ctx, "bob", h.Call)).NotTo(Succeed())
			Expect(dial().Cancel(ctx, "alice", h.Call)).To(Succeed())
			Eventually(kind.stopped, 2*time.Second).Should(BeClosed())
			_ = conn.Close()
		})
		It("answers 404 for a share that is not offered and 403 for too little access", func() {
			s := mk("only-alice", p2psharing.Audience{Mode: p2psharing.AudiencePeers, Peers: []string{"alice"}}, "")
			_, _, err := dial().Open(ctx, "bob", p2psharing.KindFolder, s.ID, "echo", nil, false)
			var re *p2psharing.RemoteError
			Expect(errors.As(err, &re)).To(BeTrue())
			Expect(re.Status).To(Equal(404))
			_, _, err = dial().Open(ctx, "alice", p2psharing.KindFolder, s.ID, "run", nil, false)
			Expect(errors.As(err, &re)).To(BeTrue())
			Expect(re.Status).To(Equal(403))
		})
	})
})
