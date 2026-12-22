package p2psharing_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2pagent"
	"github.com/mudler/LocalAI/core/services/p2pshare"
	"github.com/mudler/LocalAI/core/services/p2psharing"
)

// newCenter returns a Center over a registry with the kinds the spec needs,
// and a client whose streams reach it as peer.
func newCenter(reg *p2psharing.Registry) (*p2psharing.Center, func(peer string) *p2psharing.Client) {
	st, err := p2psharing.NewFileStore("")
	Expect(err).NotTo(HaveOccurred())
	c := p2psharing.NewCenter(st, reg, p2psharing.Directory{Paired: func(p string) bool { return p == "alice" }})
	DeferCleanup(c.Close)
	return c, func(peer string) *p2psharing.Client {
		return &p2psharing.Client{Dial: func(context.Context, string, bool) (net.Conn, error) {
			a, b := net.Pipe()
			go c.Serve(context.Background(), b, peer)
			return a, nil
		}}
	}
}

type fakeCollections struct{ dir string }

func (f fakeCollections) Exists(owner, c string) bool { return owner == "u1" && c == "Manuals" }
func (f fakeCollections) Entries(owner, c string) ([]string, error) {
	if !f.Exists(owner, c) {
		return nil, errors.New("no collection")
	}
	return []string{"a.txt", "b.txt"}, nil
}
func (f fakeCollections) EntryPath(_, _, e string) (string, error) {
	return filepath.Join(f.dir, e), nil
}

type fakeAgents struct{}

func (fakeAgents) Agent(_ context.Context, owner, id string) (p2psharing.AgentInfo, error) {
	if owner != "u1" || id != "ag1" {
		return p2psharing.AgentInfo{}, errors.New("no such agent")
	}
	return p2psharing.AgentInfo{ID: id, Name: "Writer", Description: "Writes", Tools: []p2psharing.ToolInfo{
		{ID: "addon:notes", Name: "notes"}, {ID: "mcp:web", Name: "web"},
	}}, nil
}

type fakeWorker struct{}

func (fakeWorker) Capacity(context.Context) p2psharing.Resources {
	return p2psharing.Resources{GPU: true, VRAMGB: 24, CPUCores: 16, MemoryGB: 64}
}

var _ = Describe("Kinds", func() {
	ctx := context.Background()

	Describe("folders and collections", func() {
		It("serves a folder and a collection with the pull protocol, and refuses a write access", func() {
			root := GinkgoT().TempDir()
			Expect(os.MkdirAll(filepath.Join(root, "docs"), 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(root, "docs", "hello.txt"), []byte("hello"), 0o644)).To(Succeed())
			mgr, err := p2pshare.NewManager(p2pshare.Options{Root: root})
			Expect(err).NotTo(HaveOccurred())
			coll := GinkgoT().TempDir()
			Expect(os.WriteFile(filepath.Join(coll, "a.txt"), []byte("alpha"), 0o644)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(coll, "b.txt"), []byte("beta"), 0o644)).To(Succeed())
			reg := p2psharing.NewRegistry()
			reg.Register(p2psharing.FolderKind{Mgr: mgr})
			reg.Register(p2psharing.CollectionKind{Src: fakeCollections{coll}})
			center, client := newCenter(reg)

			_, err = center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "docs", Access: p2psharing.AccessInvoke})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			_, err = center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "../etc"})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			f, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindFolder, Ref: "docs", Name: "Docs"})
			Expect(err).NotTo(HaveOccurred())
			c, err := center.Create(ctx, "u1", p2psharing.Share{Kind: p2psharing.KindCollection, Ref: "Manuals"})
			Expect(err).NotTo(HaveOccurred())
			Expect(c.Name).To(Equal("Manuals"))
			_, err = center.Create(ctx, "u9", p2psharing.Share{Kind: p2psharing.KindCollection, Ref: "Manuals", Name: "other"})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue(), "a collection of another account")

			pull := func(kind p2psharing.Kind, id string) *p2pshare.Client {
				return p2pshare.NewClient(func(ctx context.Context, peer, share string, bulk bool) (net.Conn, bool, error) {
					conn, _, err := client(peer).Open(ctx, peer, kind, share, "read", nil, bulk)
					return conn, false, err
				}, p2pshare.NewCache(GinkgoT().TempDir()))
			}
			l, err := pull(p2psharing.KindFolder, f.ID).List(ctx, "alice", f.ID, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(l.Entries).To(HaveLen(1))
			got, err := pull(p2psharing.KindFolder, f.ID).Fetch(ctx, "alice", f.ID, "hello.txt")
			Expect(err).NotTo(HaveOccurred())
			b, _ := os.ReadFile(got.Path)
			Expect(string(b)).To(Equal("hello"))

			l, err = pull(p2psharing.KindCollection, c.ID).List(ctx, "alice", c.ID, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(l.Entries).To(HaveLen(2))
			got, err = pull(p2psharing.KindCollection, c.ID).Fetch(ctx, "alice", c.ID, "b.txt")
			Expect(err).NotTo(HaveOccurred())
			b, _ = os.ReadFile(got.Path)
			Expect(string(b)).To(Equal("beta"))
			_, err = pull(p2psharing.KindCollection, c.ID).Fetch(ctx, "alice", c.ID, "sub/a.txt")
			Expect(err).To(HaveOccurred(), "a collection is one flat folder")

			By("the kind answering for the wrong share id")
			_, _, err = client("alice").Open(ctx, "alice", p2psharing.KindCollection, f.ID, "read", nil, false)
			var re *p2psharing.RemoteError
			Expect(errors.As(err, &re)).To(BeTrue())

			By("deleting the folder share frees the manager")
			Expect(center.Delete(ctx, f.ID)).To(Succeed())
			Expect(mgr.List()).To(BeEmpty())
		})
	})

	Describe("agents", func() {
		It("only exposes the tools the owner named", func() {
			srv := &p2pagent.Server{}
			reg := p2psharing.NewRegistry()
			reg.Register(p2psharing.AgentKind{Host: fakeAgents{}, Srv: srv})
			center, _ := newCenter(reg)
			_, err := center.Create(ctx, "u1", p2psharing.Share{Kind: p2psharing.KindAgent, Ref: "ag1", Params: json.RawMessage(`{"tools":["addon:missing"]}`)})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			_, err = center.Create(ctx, "u1", p2psharing.Share{Kind: p2psharing.KindAgent, Ref: "nope"})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			_, err = center.Create(ctx, "u1", p2psharing.Share{Kind: p2psharing.KindAgent, Ref: "ag1", Access: p2psharing.AccessRead})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			s, err := center.Create(ctx, "u1", p2psharing.Share{Kind: p2psharing.KindAgent, Ref: "ag1", Params: json.RawMessage(`{"tools":["mcp:web","addon:notes","mcp:web"]}`)})
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Name).To(Equal("Writer"))
			Expect(s.Access).To(Equal(p2psharing.AccessInvoke))
			p, _ := p2psharing.ParseAgentParams(s.Params)
			Expect(p.Tools).To(Equal([]string{"addon:notes", "mcp:web"}))

			cat, err := center.Catalog(ctx, "alice")
			Expect(err).NotTo(HaveOccurred())
			Expect(cat).To(HaveLen(1))
			tools := cat[0].Meta["tools"].([]p2psharing.ToolInfo)
			Expect(tools).To(HaveLen(2))
			Expect(cat[0].Summary).To(Equal("Writes"))
		})

		It("chats through the call, with the tools of the share, and ends the chat when the share is deleted", func() {
			var (
				mu   sync.Mutex
				seen p2pagent.Share
			)
			started := make(chan struct{})
			store := &memAgents{}
			srv := &p2pagent.Server{
				Store: store, Paired: func(string) bool { return true },
				Runner: func(ctx context.Context, sh p2pagent.Share, _ []byte, w p2pagent.ResponseWriter) error {
					mu.Lock()
					seen = sh
					mu.Unlock()
					w.WriteHeader(http.StatusOK)
					close(started)
					_, _ = io.WriteString(w, "data: hi\n\n")
					<-ctx.Done()
					return ctx.Err()
				},
			}
			reg := p2psharing.NewRegistry()
			reg.Register(p2psharing.AgentKind{Host: fakeAgents{}, Srv: srv})
			center, client := newCenter(reg)
			s, err := center.Create(ctx, "u1", p2psharing.Share{Kind: p2psharing.KindAgent, Ref: "ag1", Params: json.RawMessage(`{"tools":["addon:notes"]}`)})
			Expect(err).NotTo(HaveOccurred())
			store.put(p2pagent.Share{ID: s.ID, AgentID: "ag1", OwnerID: "u1", Name: s.Name, Tools: []string{"addon:notes"}})

			dial := func(ctx context.Context, peer string) (net.Conn, error) {
				conn, _, err := client(peer).Open(ctx, peer, p2psharing.KindAgent, s.ID, "chat", nil, false)
				return conn, err
			}
			body, err := p2pagent.Chat(ctx, dial, "alice", s.ID, []byte(`{"messages":[]}`))
			Expect(err).NotTo(HaveOccurred())
			Eventually(started).Should(BeClosed())
			mu.Lock()
			Expect(seen.Tools).To(Equal([]string{"addon:notes"}))
			Expect(seen.OwnerID).To(Equal("u1"))
			mu.Unlock()

			done := make(chan struct{})
			go func() { _, _ = io.ReadAll(body); close(done) }()
			Expect(center.Delete(ctx, s.ID)).To(Succeed())
			Eventually(done, 5*time.Second).Should(BeClosed())
		})
	})

	Describe("workers", func() {
		var (
			center *p2psharing.Center
			client func(string) *p2psharing.Client
			book   *p2psharing.LeaseBook
		)
		BeforeEach(func() {
			book = p2psharing.NewLeaseBook()
			reg := p2psharing.NewRegistry()
			reg.Register(p2psharing.WorkerKind{Host: fakeWorker{}, Book: book})
			center, client = newCenter(reg)
		})

		It("defaults the offer to the machine and refuses more than it has", func() {
			_, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindWorker, Name: "big", Params: json.RawMessage(`{"resources":{"vram_gb":80}}`)})
			Expect(errors.Is(err, p2psharing.ErrInvalid)).To(BeTrue())
			s, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindWorker, Name: "mine"})
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Access).To(Equal(p2psharing.AccessLend))
			p, _ := p2psharing.ParseWorkerParams(s.Params)
			Expect(p.Resources.VRAMGB).To(Equal(24))
		})

		It("registers the node on approval and drains it when the lender revokes", func() {
			s, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindWorker, Name: "gpu"})
			Expect(err).NotTo(HaveOccurred())
			sink := &recordSink{registered: make(chan p2psharing.Lease, 1), drained: make(chan string, 1)}
			ended := make(chan error, 1)
			go func() { ended <- client("alice").Borrow(ctx, "alice", s.ID, sink, nil) }()

			var lease p2psharing.Lease
			Eventually(func() int {
				l := book.List()
				if len(l) > 0 {
					lease = l[0]
				}
				return len(l)
			}).Should(Equal(1))
			Expect(lease.State).To(Equal(p2psharing.LeasePending))
			Expect(lease.Borrower).To(Equal("alice"))
			Consistently(sink.registered, 200*time.Millisecond).ShouldNot(Receive())

			_, err = book.Approve(lease.ID, &p2psharing.Caps{MaxVRAMGB: 8})
			Expect(err).NotTo(HaveOccurred())
			var got p2psharing.Lease
			Eventually(sink.registered).Should(Receive(&got))
			Expect(got.Caps.MaxVRAMGB).To(Equal(8))

			Expect(book.Revoke(lease.ID)).To(Succeed())
			Eventually(sink.drained).Should(Receive(Equal("the lender ended the lease")))
			Eventually(ended).Should(Receive(BeNil()))
		})

		It("drains when the share is deleted, and tells a refused borrower", func() {
			s, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindWorker, Name: "gpu"})
			Expect(err).NotTo(HaveOccurred())
			sink := &recordSink{registered: make(chan p2psharing.Lease, 1), drained: make(chan string, 1)}
			go func() { _ = client("alice").Borrow(ctx, "alice", s.ID, sink, nil) }()
			var lease p2psharing.Lease
			Eventually(func() int {
				l := book.List()
				if len(l) > 0 {
					lease = l[0]
				}
				return len(l)
			}).Should(Equal(1))
			_, _ = book.Approve(lease.ID, nil)
			Eventually(sink.registered).Should(Receive())
			Expect(center.Delete(ctx, s.ID)).To(Succeed())
			Eventually(sink.drained).Should(Receive())

			s2, err := center.Create(ctx, "admin", p2psharing.Share{Kind: p2psharing.KindWorker, Name: "gpu2"})
			Expect(err).NotTo(HaveOccurred())
			refused := make(chan error, 1)
			go func() {
				refused <- client("alice").Borrow(ctx, "alice", s2.ID, &recordSink{registered: make(chan p2psharing.Lease, 1), drained: make(chan string, 1)}, nil)
			}()
			Eventually(func() int {
				for _, l := range book.List() {
					if l.Share == s2.ID {
						_ = book.Deny(l.ID)
						return 1
					}
				}
				return 0
			}).Should(Equal(1))
			Eventually(refused).Should(Receive(MatchError(ContainSubstring("refused"))))
		})
	})
})

type recordSink struct {
	registered chan p2psharing.Lease
	drained    chan string
}

func (r *recordSink) Register(_ context.Context, _, _ string, l p2psharing.Lease) error {
	r.registered <- l
	return nil
}
func (r *recordSink) Beat(context.Context, string, string)         {}
func (r *recordSink) Drain(_ context.Context, _, _, reason string) { r.drained <- reason }

type memAgents struct {
	mu sync.Mutex
	m  map[string]p2pagent.Share
}

func (s *memAgents) put(sh p2pagent.Share) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]p2pagent.Share{}
	}
	s.m[sh.ID] = sh
}
func (s *memAgents) Put(_ context.Context, sh p2pagent.Share) (p2pagent.Share, error) { return sh, nil }
func (s *memAgents) Get(_ context.Context, id string) (p2pagent.Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sh, ok := s.m[id]; ok {
		return sh, nil
	}
	return p2pagent.Share{}, p2pagent.ErrNotFound
}
func (s *memAgents) List(context.Context) ([]p2pagent.Share, error) { return nil, nil }
func (s *memAgents) Delete(context.Context, string) error           { return nil }
