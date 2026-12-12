package p2prelay_test

import (
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
)

// rawCall sends req with exactly the version v, as a peer of that version
// would, and decodes the reply without any version rewriting.
func rawCall(h host.Host, r *testRelay, proto protocol.ID, req, resp any) {
	Expect(connect(h, r)).To(Succeed())
	s, err := h.NewStream(ctxT(10*time.Second), r.h.ID(), proto)
	Expect(err).ToNot(HaveOccurred())
	defer func() { _ = s.Close() }()
	Expect(relayproto.Write(s, req)).To(Succeed())
	Expect(relayproto.Read(s, resp)).To(Succeed())
}

var _ = Describe("relay replies in the version of the request", func() {
	var (
		srv, member, stranger host.Host
		r                     *testRelay
	)

	BeforeEach(func() {
		srv, member, stranger = newPeer(), newPeer(), newPeer()
		r = startRelay(testConfig(false, srv))
		push(srv, r, relayproto.OpReplace, member)
	})

	for _, v := range []int{1, 2} {
		v := v
		It("answers admin operations of an admin with v matching the request", func() {
			for _, req := range []relayproto.Request{
				{V: v, Op: relayproto.OpList},
				{V: v, Op: relayproto.OpStatus},
				{V: v, Op: relayproto.OpLimits},
				{V: v, Op: relayproto.OpAdd, Seq: seq() + 1e9, Peers: []relayproto.Peer{{ID: member.ID().String()}}},
				{V: v, Op: "nonsense"}, // refusals carry the version too
			} {
				var resp relayproto.Response
				rawCall(srv, r, relayproto.AdminID, req, &resp)
				Expect(resp.V).To(Equal(v), req.Op)
			}
		})

		It("answers the public status of a non-admin with v matching the request", func() {
			var resp relayproto.Response
			rawCall(member, r, relayproto.AdminID, relayproto.Request{V: v, Op: relayproto.OpStatus}, &resp)
			Expect(resp.OK).To(BeTrue())
			Expect(resp.V).To(Equal(v))
			rawCall(member, r, relayproto.AdminID, relayproto.Request{V: v, Op: relayproto.OpList}, &resp)
			Expect(resp.OK).To(BeFalse())
			Expect(resp.V).To(Equal(v))
		})

		It("answers the pass protocol with v matching the request", func() {
			_, err := call(srv, r, relayproto.Request{Op: relayproto.OpPass,
				Pass: &relayproto.Pass{Code: "pass-code-0123456789", TTLSeconds: 600}})
			Expect(err).ToNot(HaveOccurred())
			// A second pending pass lets the refused try reach the pass stream.
			_, err = call(srv, r, relayproto.Request{Op: relayproto.OpPass,
				Pass: &relayproto.Pass{Code: "second-code-0123456", TTLSeconds: 600}})
			Expect(err).ToNot(HaveOccurred())
			var ok, refused relayproto.PassResponse
			rawCall(stranger, r, relayproto.PassID, relayproto.PassRequest{V: v, Code: "pass-code-0123456789"}, &ok)
			Expect(ok.OK).To(BeTrue())
			Expect(ok.V).To(Equal(v))
			other := newPeer()
			rawCall(other, r, relayproto.PassID, relayproto.PassRequest{V: v, Code: "wrong-code-0123456789"}, &refused)
			Expect(refused.OK).To(BeFalse())
			Expect(refused.V).To(Equal(v))
		})
	}

	It("refuses an unknown version in version 1, which every peer reads", func() {
		var resp relayproto.Response
		rawCall(srv, r, relayproto.AdminID, relayproto.Request{V: 3, Op: relayproto.OpList}, &resp)
		Expect(resp.OK).To(BeFalse())
		Expect(resp.V).To(Equal(1))
	})
})
