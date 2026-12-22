package p2pshare_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2pshare"
)

var _ = Describe("shares", func() {
	var (
		root, outside string
		m             *p2pshare.Manager
		state         string
	)

	BeforeEach(func() {
		root, outside = GinkgoT().TempDir(), GinkgoT().TempDir()
		state = filepath.Join(root, "p2p", "shares.json")
		write(root, "docs/a.txt", "alpha")
		write(root, "p2p/identity.key", "secret")
		write(outside, "x.txt", "x")
		var err error
		m, err = p2pshare.NewManager(p2pshare.Options{
			Root: root, StatePath: state, Deny: []string{filepath.Join(root, "p2p")},
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("creates, lists and deletes a share, and keeps it over a restart", func() {
		s, err := m.Create(p2pshare.CreateRequest{Name: "Docs", Path: "docs"}, "admin")
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Access).To(Equal("read"))
		Expect(s.Kind).To(Equal("path"))
		Expect(s.Path).To(Equal("docs"))
		Expect(m.List()).To(HaveLen(1))

		again, err := p2pshare.NewManager(p2pshare.Options{Root: root, StatePath: state})
		Expect(err).NotTo(HaveOccurred())
		Expect(again.List()).To(HaveLen(1))

		Expect(m.Delete(s.ID)).To(Succeed())
		Expect(m.List()).To(BeEmpty())
		Expect(m.Delete(s.ID)).To(MatchError(p2pshare.ErrNotFound))
	})

	It("accepts an absolute path inside the root", func() {
		s, err := m.Create(p2pshare.CreateRequest{Name: "Docs", Path: filepath.Join(root, "docs")}, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Path).To(Equal("docs"))
	})

	DescribeTable("refuses a path that leaves the allowed root",
		func(p func() string) {
			_, err := m.Create(p2pshare.CreateRequest{Name: "Bad", Path: p()}, "")
			Expect(err).To(MatchError(p2pshare.ErrInvalid))
		},
		Entry("parent traversal", func() string { return "../" + filepath.Base(outside) }),
		Entry("traversal inside a path", func() string { return "docs/../../" + filepath.Base(outside) }),
		Entry("backslash traversal", func() string { return `docs\..\..` }),
		Entry("an absolute path outside", func() string { return outside }),
		Entry("the root itself", func() string { return "." }),
		Entry("the root as an absolute path", func() string { return root }),
		Entry("an empty path", func() string { return "" }),
		Entry("a path that does not exist", func() string { return "nope" }),
		Entry("a file", func() string { return "docs/a.txt" }),
		Entry("the identity folder", func() string { return "p2p" }),
	)

	It("refuses a symlink that points outside the root", func() {
		Expect(os.Symlink(outside, filepath.Join(root, "link"))).To(Succeed())
		_, err := m.Create(p2pshare.CreateRequest{Name: "Link", Path: "link"}, "")
		Expect(err).To(MatchError(p2pshare.ErrInvalid))
	})

	It("refuses a folder that holds a denied path", func() {
		Expect(os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)).To(Succeed())
		deny, err := p2pshare.NewManager(p2pshare.Options{Root: root, Deny: []string{filepath.Join(root, "a", "b", "key")}})
		Expect(err).NotTo(HaveOccurred())
		_, err = deny.Create(p2pshare.CreateRequest{Name: "A", Path: "a"}, "")
		Expect(err).To(MatchError(p2pshare.ErrInvalid))
	})

	It("refuses bad names, duplicates, collections and write access", func() {
		_, err := m.Create(p2pshare.CreateRequest{Name: " ", Path: "docs"}, "")
		Expect(err).To(MatchError(p2pshare.ErrInvalid))
		_, err = m.Create(p2pshare.CreateRequest{Name: "ok", Path: "docs", Access: "write"}, "")
		Expect(err).To(MatchError(p2pshare.ErrUnsupported))
		_, err = m.Create(p2pshare.CreateRequest{Name: "ok", Kind: "collection", Collection: "c"}, "")
		Expect(err).To(MatchError(p2pshare.ErrUnsupported))
		_, err = m.Create(p2pshare.CreateRequest{Name: "ok", Path: "docs"}, "")
		Expect(err).NotTo(HaveOccurred())
		_, err = m.Create(p2pshare.CreateRequest{Name: "OK", Path: "docs"}, "")
		Expect(err).To(MatchError(p2pshare.ErrConflict))
	})

	It("offers a share to the peers it names, or to everybody", func() {
		all, err := m.Create(p2pshare.CreateRequest{Name: "All", Path: "docs"}, "")
		Expect(err).NotTo(HaveOccurred())
		some, err := m.Create(p2pshare.CreateRequest{Name: "Some", Path: "docs", Peers: []string{"peerA"}}, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Visible("peerA")).To(HaveLen(2))
		Expect(m.Visible("peerB")).To(ConsistOf(HaveField("ID", all.ID)))
		_ = some
	})

	It("lets an audience hook replace the peer list", func() {
		g, err := p2pshare.NewManager(p2pshare.Options{Root: root, Audience: func(peer string, s p2pshare.Share) bool { return peer == "member" }})
		Expect(err).NotTo(HaveOccurred())
		_, err = g.Create(p2pshare.CreateRequest{Name: "G", Path: "docs"}, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.Visible("member")).To(HaveLen(1))
		Expect(g.Visible("other")).To(BeEmpty())
	})
})
