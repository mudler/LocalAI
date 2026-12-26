//go:build auth

package application

import (
	"context"
	"os"
	"path/filepath"

	"github.com/libp2p/go-libp2p/core/peerstore"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2pshare"
	"github.com/mudler/LocalAI/core/services/p2psharing"
)

var _ = Describe("folder shares between paired instances", func() {
	var (
		ctx          = context.Background()
		owner, guest *Application
		rtO, rtG     *p2pRuntime
		ownerData    string
		share        p2psharing.Share
	)

	BeforeEach(func() {
		owner, rtO = shareServer()
		guest, rtG = shareServer()
		ownerData = owner.ApplicationConfig().DataPath
		Expect(os.MkdirAll(filepath.Join(ownerData, "docs", "sub"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(ownerData, "docs", "hello.txt"), []byte("hello"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(ownerData, "docs", "sub", "deep.txt"), []byte("deep"), 0o644)).To(Succeed())

		// Both sides approved each other, as a LAN pairing does.
		Expect(rtO.pair.PairLAN(ctx, rtG.host.ID(), "guest")).To(Succeed())
		rtO.reload()
		Expect(rtG.pair.PairLAN(ctx, rtO.host.ID(), "owner")).To(Succeed())
		rtG.reload()
		rtG.host.Libp2p().Peerstore().AddAddrs(rtO.host.ID(), rtO.host.Libp2p().Addrs(), peerstore.TempAddrTTL)

		var err error
		share, err = owner.P2PShares().CreateShare(ctx, "admin", p2papi.CreateShareRequest{Kind: p2psharing.KindFolder, Name: "Docs", Ref: "docs"})
		Expect(err).ToNot(HaveOccurred())
	})

	It("uses the protocols that the packages document", func() {
		Expect(string(p2pnet.ProtoFileShare)).To(Equal(p2pshare.Protocol))
		Expect(string(p2pnet.ProtoShare)).To(Equal(p2psharing.Protocol))
	})

	It("keeps the shares inside the data path and out of the identity folder", func() {
		svc := owner.P2PShares()
		for _, p := range []string{"../etc", "p2p", ownerData, "/etc"} {
			_, err := svc.CreateShare(ctx, "admin", p2papi.CreateShareRequest{Kind: p2psharing.KindFolder, Name: "bad", Ref: p})
			Expect(err).To(MatchError(p2papi.ErrInvalid), p)
		}
		_, err := svc.CreateShare(ctx, "admin", p2papi.CreateShareRequest{Kind: p2psharing.KindFolder, Name: "w", Ref: "docs", Access: "write"})
		Expect(err).To(MatchError(p2papi.ErrInvalid))
		_, err = svc.CreateShare(ctx, "admin", p2papi.CreateShareRequest{Kind: p2psharing.KindFolder, Name: "p", Ref: "docs", Audience: p2psharing.Audience{Mode: p2psharing.AudiencePeers, Peers: []string{"not-a-peer"}}})
		Expect(err).To(MatchError(p2papi.ErrInvalid))
		list, err := svc.ListShares(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(list).To(HaveLen(1))
	})

	It("needs the mode share", func() {
		off := newP2PTestApp("off", GinkgoT().TempDir(), nil)
		_, err := off.P2PShares().ListShares(ctx)
		var me *p2papi.ModeError
		Expect(err).To(BeAssignableToTypeOf(me))
	})

	It("offers the share to the paired peer, which mounts, reads and loses it on revocation", func() {
		By("listing what the owner offers")
		got, err := guest.P2PShares().SharedWithMe(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Peers).To(HaveLen(1))
		Expect(got.Peers[0].Online).To(BeTrue())
		Expect(got.Peers[0].Shares).To(HaveLen(1))
		ref := got.Peers[0].Shares[0].Ref
		Expect(got.Peers[0].Shares[0].Mounted).To(BeFalse())

		By("refusing to read a share that is not mounted")
		_, err = guest.P2PShares().ListRemote(ctx, ref, "")
		Expect(err).To(MatchError(p2pshare.ErrNotFound))

		By("mounting it and reading a folder and a file")
		_, err = guest.P2PShares().MountRemote(ctx, rtO.host.ID().String(), share.ID)
		Expect(err).ToNot(HaveOccurred())
		l, err := guest.P2PShares().ListRemote(ctx, ref, "")
		Expect(err).ToNot(HaveOccurred())
		Expect(l.Entries).To(HaveLen(2))
		f, err := guest.P2PShares().FetchRemote(ctx, ref, "sub/deep.txt")
		Expect(err).ToNot(HaveOccurred())
		b, _ := os.ReadFile(f.Path)
		Expect(string(b)).To(Equal("deep"))
		_, err = guest.P2PShares().FetchRemote(ctx, ref, "../../identity.key")
		Expect(err).To(HaveOccurred())

		By("losing the mount when the owner deletes the share")
		Expect(owner.P2PShares().DeleteShare(ctx, share.ID)).To(Succeed())
		_, err = guest.P2PShares().ListRemote(ctx, ref, "")
		Expect(err).To(MatchError(p2pshare.ErrRevoked))
		_, err = guest.P2PShares().ListRemote(ctx, ref, "")
		Expect(err).To(MatchError(p2pshare.ErrNotFound), "the mount is gone")
	})

	It("closes the door on a peer that is no longer paired, and the peer reads its cache", func() {
		ref := rtO.host.ID().String() + ":" + share.ID
		_, err := guest.P2PShares().MountRemote(ctx, rtO.host.ID().String(), share.ID)
		Expect(err).ToNot(HaveOccurred())
		_, err = guest.P2PShares().ListRemote(ctx, ref, "")
		Expect(err).ToNot(HaveOccurred())
		_, err = guest.P2PShares().FetchRemote(ctx, ref, "hello.txt")
		Expect(err).ToNot(HaveOccurred())

		By("unpairing the guest on the owner")
		devs, err := owner.P2P().ListDevices(ctx, "")
		Expect(err).ToNot(HaveOccurred())
		Expect(devs).To(HaveLen(1))
		Expect(owner.P2P().RevokeDevice(ctx, devs[0].ID, "admin")).To(Succeed())

		By("answering from the cache, marked stale")
		Eventually(func() bool {
			l, err := guest.P2PShares().ListRemote(ctx, ref, "")
			return err == nil && l.Stale
		}, "30s", "500ms").Should(BeTrue())
		f, err := guest.P2PShares().FetchRemote(ctx, ref, "hello.txt")
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Stale).To(BeTrue())
		_, err = guest.P2PShares().FetchRemote(ctx, ref, "sub/deep.txt")
		Expect(err).To(MatchError(p2pshare.ErrOffline))
	})
})
