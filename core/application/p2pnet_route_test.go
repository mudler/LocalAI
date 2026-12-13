//go:build auth

package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/localaitools/inproc"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/p2ppair"
	"github.com/mudler/LocalAI/core/services/testutil"
)

// testPeerLink is the peer link of one frontend on a fake bus: it counts the
// requests and can fail them.
type testPeerLink struct {
	*testutil.FakeBus
	sent atomic.Int32
	fail atomic.Pointer[error]
}

func (l *testPeerLink) RequestInstance(instance, subject string, data []byte, timeout time.Duration) ([]byte, error) {
	l.sent.Add(1)
	if err := l.fail.Load(); err != nil {
		return nil, *err
	}
	return l.FakeBus.RequestInstance(instance, subject, data, timeout)
}

type p2pTestCluster struct {
	db   *gorm.DB
	bus  *testutil.FakeBus
	data string
	dead atomic.Bool
}

func newP2PTestCluster() *p2pTestCluster {
	db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
	Expect(err).ToNot(HaveOccurred())
	Expect(migrateP2POwners(context.Background(), db)).To(Succeed())
	return &p2pTestCluster{db: db, bus: testutil.NewFakeBus(), data: GinkgoT().TempDir()}
}

// frontend is one replica; an empty data path means the shared one.
func (c *p2pTestCluster) frontend(instance, data string) (*Application, *testPeerLink) {
	if data == "" {
		data = c.data
	}
	a := newP2PTestApp("share", data, c.db)
	link := &testPeerLink{FakeBus: c.bus}
	n := a.p2p()
	n.identityLockDB = func() *gorm.DB { return c.db }
	n.identityRetryBase = time.Hour
	n.cluster.Store(&p2pCluster{
		self: instance, store: newP2POwnerStore(c.db), bus: c.bus, replies: link,
		live: func(context.Context, string) (bool, error) { return !c.dead.Load(), nil },
	})
	Expect(n.watchOwnerChanges()).To(Succeed())
	Expect(n.serveOwnerCalls()).To(Succeed())
	return a, link
}

var _ = Describe("P2P of frontends that share an identity", func() {
	ctx := context.Background()
	none := p2papi.RelayChoice{Mode: "none"}

	var (
		c      *p2pTestCluster
		a, b   *Application
		link   *testPeerLink
		server *p2pRuntime
	)
	BeforeEach(func() {
		c = newP2PTestCluster()
		a, _ = c.frontend("a", "")
		b, link = c.frontend("b", "")
		a.ServeP2PHTTP(http.NotFoundHandler(), p2pOnlyForTest(a))
		Expect(a.StartP2PNet()).To(Succeed())
		Expect(b.StartP2PNet()).To(MatchError(errIdentityInUse))
		server, _ = a.p2p().runtime()
		signInUser(a, "alice", auth.RoleUser, true)
	})

	It("forwards LAN comparisons and the decision for that session to the owner", func() {
		server.lan = newLANSessions("owner")
		server.lan.runtime.Store(server)
		ch, finish, ok := server.lan.begin(server.host.ID(), hintPeer(), "other", "1", "", make([]byte, 32), make([]byte, 32))
		Expect(ok).To(BeTrue())
		defer finish(false)
		state, err := b.P2P().LAN(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(state.Name).To(Equal("owner"))
		Expect(state.Peers).To(HaveLen(1))
		p := state.Peers[0]
		reject := false
		Expect(b.P2P().DecideLAN(ctx, p2papi.LANDecision{PeerID: p.PeerID, SessionID: p.SessionID, Approve: &reject})).To(Succeed())
		Expect(ch).To(Receive(BeFalse()))
	})

	It("answers the status of the owner", func() {
		want, err := a.P2P().Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		got, err := b.P2P().Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(got.Running).To(BeTrue())
		Expect(got.PeerID).To(Equal(want.PeerID))
		Expect(got.Addrs).To(ConsistOf(want.Addrs))
		Expect(b.P2PEnabled()).To(BeTrue())
		Expect(link.sent.Load()).To(BeNumerically(">", 0))
	})

	It("mints, redeems, lists and revokes through the follower", func() {
		m, err := b.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", Label: "laptop", Relays: none})
		Expect(err).ToNot(HaveOccurred())
		l, err := p2ppair.ParseLink(m.Link)
		Expect(err).ToNot(HaveOccurred())
		Expect(l.Peer.String()).To(Equal(server.host.ID().String()))
		for _, app := range []*Application{a, b} {
			invs, err := app.P2P().ListInvites(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(invs).To(HaveLen(1))
			Expect(invs[0].ID).To(Equal(m.ID))
		}

		h, client := device(server)
		code, _ := redeemCode(client, server, codeOf(m.Link))
		Expect(code).To(Equal(http.StatusOK))
		devs, err := b.P2P().ListDevices(ctx, "")
		Expect(err).ToNot(HaveOccurred())
		Expect(devs).To(HaveLen(1))
		Expect(devs[0].Online).To(BeTrue())
		Expect(b.P2P().RenameDevice(ctx, devs[0].ID, "renamed")).To(Succeed())

		Expect(server.paired(h.ID())).To(BeTrue())
		Expect(b.P2P().RevokeDevice(ctx, devs[0].ID, "admin")).To(Succeed())
		Expect(server.paired(h.ID())).To(BeFalse())
	})

	It("keeps the errors of the owner", func() {
		err := b.P2P().CancelInvite(ctx, "nope")
		Expect(err).To(MatchError(p2papi.ErrNotFound))
		_, err = b.P2PUsers().MyPairing(ctx, "nobody")
		Expect(err).To(MatchError(p2papi.ErrPairNeedsAccount))
		_, err = b.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", TTLSeconds: -1})
		Expect(err).To(MatchError(p2papi.ErrInvalid))
	})

	It("serves the routes of signed-in users and of split workers", func() {
		mine, err := b.P2PUsers().MyPairing(ctx, "alice")
		Expect(err).ToNot(HaveOccurred())
		Expect(mine.Available).To(BeTrue())
		m, err := b.P2PUsers().MintMyInvite(ctx, "alice", p2papi.MyMintRequest{Label: "phone"})
		Expect(err).ToNot(HaveOccurred())
		invs, err := b.P2PUsers().ListMyInvites(ctx, "alice")
		Expect(err).ToNot(HaveOccurred())
		Expect(invs).To(HaveLen(1))
		Expect(b.P2PUsers().CancelMyInvite(ctx, "alice", m.ID)).To(Succeed())

		want, err := a.P2PSplit().ListSplitWorkers(ctx)
		Expect(err).ToNot(HaveOccurred())
		got, err := b.P2PSplit().ListSplitWorkers(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(want))
		wa, err := a.SplitAssignment(ctx, "node-1")
		Expect(err).ToNot(HaveOccurred())
		wb, err := b.SplitAssignment(ctx, "node-1")
		Expect(err).ToNot(HaveOccurred())
		Expect(wb).To(Equal(wa))
		before := link.sent.Load()
		_, err = b.DetachSplitWorkers(ctx, "node-1")
		Expect(err).ToNot(HaveOccurred())
		Expect(link.sent.Load()).To(Equal(before + 1))
	})

	It("never forwards a request that arrived over P2P", func() {
		_, err := b.P2P().ListInvites(p2papi.WithPeer(ctx, "somebody"))
		var me *p2papi.ModeError
		Expect(errors.As(err, &me)).To(BeTrue())
		Expect(link.sent.Load()).To(BeZero())
	})

	It("says that the owner cannot be reached, and still revokes a user's devices", func() {
		m, err := b.P2PUsers().MintMyInvite(ctx, "alice", p2papi.MyMintRequest{Label: "phone"})
		Expect(err).ToNot(HaveOccurred())
		_, client := device(server)
		code, _ := redeemCode(client, server, codeOf(m.Link))
		Expect(code).To(Equal(http.StatusOK))

		c.dead.Store(true)
		b.p2p().owner.invalidate()
		st, err := b.P2P().Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Running).To(BeFalse())
		Expect(st.Enabled).To(BeTrue())
		Expect(st.Mode).To(Equal("share"))
		Expect(st.Error).To(ContainSubstring("cannot be reached"))
		_, err = b.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", Relays: none})
		Expect(err).To(MatchError(p2papi.ErrUnavailable))
		Expect(b.P2PEnabled()).To(BeFalse())

		var broadcasts atomic.Int32
		_, err = messaging.SubscribeJSON(c.bus, messaging.SubjectCacheInvalidateP2PPeers, func(messaging.CacheInvalidateEvent) { broadcasts.Add(1) })
		Expect(err).ToNot(HaveOccurred())
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(b.RevokeUserDevices(canceled, "alice", "admin")).To(Succeed())
		Expect(broadcasts.Load()).To(BeEquivalentTo(1))
		devs, err := a.P2P().ListDevices(ctx, "alice")
		Expect(err).ToNot(HaveOccurred())
		Expect(devs[0].Status).To(Equal("revoked"))
	})

	It("says that the owner cannot be reached while a released identity waits for its next owner", func() {
		// B hears nothing, so it does not take over yet.
		for _, s := range b.p2p().clusterSubs {
			Expect(s.Unsubscribe()).To(Succeed())
		}
		a.StopP2PNet()
		b.p2p().owner.invalidate()
		_, err := b.P2P().ListInvites(ctx)
		Expect(err).To(MatchError(p2papi.ErrUnavailable))
	})

	It("retries once when nothing ran, and never after an unknown outcome", func() {
		for _, tc := range []struct {
			err  error
			sent int32
		}{
			{fmt.Errorf("%w: refused", messaging.ErrNotDelivered), 2},
			{errors.New("the reply was lost"), 1},
			{messaging.ErrPayloadTooLarge, 1},
		} {
			link.sent.Store(0)
			link.fail.Store(&tc.err)
			_, err := b.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", Relays: none})
			Expect(err).To(MatchError(p2papi.ErrUnavailable), tc.err.Error())
			Expect(link.sent.Load()).To(Equal(tc.sent), tc.err.Error())
		}
	})

	It("looks again, once, when the recorded frontend answers that it is not the owner", func() {
		_, _ = c.frontend("idle", "")
		Expect(newP2POwnerStore(c.db).Claim(ctx, server.host.ID().String(), "idle", nil, false)).To(Succeed())
		b.p2p().owner.invalidate()
		_, err := b.P2P().ListInvites(ctx)
		Expect(err).To(MatchError(p2papi.ErrUnavailable))
		Expect(link.sent.Load()).To(BeEquivalentTo(2))
	})

	It("leaves a frontend with its own identity to itself", func() {
		own, ownLink := c.frontend("own", GinkgoT().TempDir())
		Expect(own.StartP2PNet()).To(Succeed())
		mine, err := own.P2P().Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		theirs, err := a.P2P().Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(mine.PeerID).ToNot(Equal(theirs.PeerID))
		Expect(ownLink.sent.Load()).To(BeZero())

		own.ApplicationConfig().P2P.Mode = string(config.P2PModeOff)
		Expect(own.RestartP2PNet()).To(Succeed())
		st, err := own.P2P().Status(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Enabled).To(BeFalse())
		Expect(ownLink.sent.Load()).To(BeZero())
	})

	It("answers the REST routes as the owner does", func() {
		m, err := a.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", Label: "laptop", Relays: none})
		Expect(err).ToNot(HaveOccurred())
		_, client := device(server)
		code, _ := redeemCode(client, server, codeOf(m.Link))
		Expect(code).To(Equal(http.StatusOK))

		call := func(app *Application, method, path, body string) (int, string) {
			e := echo.New()
			svc := app.P2P()
			e.GET("/status", p2papi.StatusEndpoint(svc))
			e.GET("/invites", p2papi.ListInvitesEndpoint(svc))
			e.GET("/devices", p2papi.ListDevicesEndpoint(svc))
			e.DELETE("/invites/:id", p2papi.CancelInviteEndpoint(svc))
			e.POST("/invites", p2papi.MintInviteEndpoint(svc))
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			return rec.Code, rec.Body.String()
		}
		for _, r := range [][3]string{
			{"GET", "/invites", ""},
			{"GET", "/devices", ""},
			{"DELETE", "/invites/nope", ""},
			{"DELETE", "/invites/" + m.ID, ""},
			{"POST", "/invites", `{"kind":"remote","relays":"none"}`},
		} {
			wantCode, wantBody := call(a, r[0], r[1], r[2])
			gotCode, gotBody := call(b, r[0], r[1], r[2])
			Expect(gotCode).To(Equal(wantCode), r[0]+" "+r[1])
			Expect(gotBody).To(MatchJSON(wantBody), r[0]+" "+r[1])
		}
		c.dead.Store(true)
		b.p2p().owner.invalidate()
		status, _ := call(b, "GET", "/devices", "")
		Expect(status).To(Equal(http.StatusServiceUnavailable))
		status, _ = call(b, "GET", "/status", "")
		Expect(status).To(Equal(http.StatusOK))
	})

	It("gives the assistant of a follower the devices of the owner", func() {
		m, err := a.P2P().MintInvite(ctx, "admin", p2papi.MintRequest{Kind: "device", Label: "laptop", Relays: none})
		Expect(err).ToNot(HaveOccurred())
		_, client := device(server)
		code, _ := redeemCode(client, server, codeOf(m.Link))
		Expect(code).To(Equal(http.StatusOK))
		assistant := &inproc.Client{P2P: b.P2P(), P2PSplit: b.P2PSplit()}
		devs, err := assistant.ListP2PDevices(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(devs).To(HaveLen(1))
	})
})

var _ = Describe("P2P calls between frontends", func() {
	ctx := context.Background()

	It("has a routing decision for every method of the P2P interfaces", func() {
		local := []string{"Redeem", "Routes", "DeviceSession", "UserPairing", "SetUserPairing"}
		var served []string
		for _, op := range p2pOps {
			served = append(served, op.method)
		}
		want := []string{"SplitAssignment", "DetachSplitWorkers", "RevokeUserDevices"}
		for _, t := range []reflect.Type{
			reflect.TypeFor[p2papi.Service](), reflect.TypeFor[p2papi.UserService](), reflect.TypeFor[p2papi.SplitService](),
		} {
			for i := range t.NumMethod() {
				name := t.Method(i).Name
				if slices.Contains(local, name) {
					Expect(served).ToNot(ContainElement(name))
					continue
				}
				want = append(want, name)
				// The routed type must declare the method; an inherited
				// local one would never be forwarded.
				m, ok := reflect.TypeFor[p2pRouted]().MethodByName(name)
				Expect(ok).To(BeTrue(), name)
				file, _ := runtimeFile(m.Func)
				Expect(file).To(HaveSuffix("p2pnet_route.go"), name)
			}
		}
		Expect(served).To(ConsistOf(want))
	})

	DescribeTable("keeps an error across the wire, with the same answer",
		func(cause error) {
			answer := func(err error) (int, string) {
				e := echo.New()
				rec := httptest.NewRecorder()
				e.GET("/x", p2papi.ListInvitesEndpoint(failingP2P{err: err}))
				e.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
				return rec.Code, rec.Body.String()
			}
			back := decodeP2PError(encodeP2PError(cause))
			Expect(back.Error()).To(Equal(cause.Error()))
			wantCode, wantBody := answer(cause)
			gotCode, gotBody := answer(back)
			Expect(gotCode).To(Equal(wantCode))
			Expect(gotBody).To(Equal(wantBody))
		},
		Entry("mode", &p2papi.ModeError{Mode: "off", Need: "share"}),
		Entry("invite", p2papi.ErrInviteInvalid),
		Entry("rate", p2papi.ErrRateLimited),
		Entry("sign-in", p2papi.ErrSignInRefused),
		Entry("not found", p2papi.ErrNotFound),
		Entry("forbidden", fmt.Errorf("%w: no", p2papi.ErrForbidden)),
		Entry("invalid", fmt.Errorf("%w: bad", p2papi.ErrInvalid)),
		Entry("conflict", fmt.Errorf("%w: twice", p2papi.ErrConflict)),
		Entry("limit", fmt.Errorf("%w: ten", p2papi.ErrLimitReached)),
		Entry("pair account", p2papi.ErrPairNeedsAccount),
		Entry("account", p2papi.ErrNeedsAccount),
		Entry("unavailable", fmt.Errorf("%w: no relay manager", p2papi.ErrUnavailable)),
		Entry("internal", errors.New("the database is gone")),
	)

	It("keeps the split refusal and the mode of a mode error", func() {
		Expect(decodeP2PError(encodeP2PError(nodes.ErrSplitUnavailable))).To(MatchError(nodes.ErrSplitUnavailable))
		var me *p2papi.ModeError
		Expect(errors.As(decodeP2PError(encodeP2PError(&p2papi.ModeError{Mode: "connect", Need: "share"})), &me)).To(BeTrue())
		Expect(*me).To(Equal(p2papi.ModeError{Mode: "connect", Need: "share"}))
	})

	It("runs nothing for another identity, with no host, or for an unknown operation", func() {
		c := newP2PTestCluster()
		a, _ := c.frontend("a", "")
		n := a.p2p()
		ask := func(op, peer string) p2pOwnerReply {
			var rep p2pOwnerReply
			raw := n.serveOwnerCall([]byte(fmt.Sprintf(`{"op":%q,"peer_id":%q,"args":{}}`, op, peer)))
			Expect(json.Unmarshal(raw, &rep)).To(Succeed())
			return rep
		}
		Expect(ask("list_invites", "x").NotOwner).To(BeTrue())
		Expect(a.StartP2PNet()).To(Succeed())
		rt, _ := n.runtime()
		Expect(ask("list_invites", "x").NotOwner).To(BeTrue())
		Expect(ask("redeem", rt.host.ID().String()).Err.Kind).To(Equal("invalid"))
		Expect(ask("list_invites", rt.host.ID().String()).Result).ToNot(BeEmpty())
	})

	It("stays local on a standalone server", func() {
		a := newP2PTestApp("off", GinkgoT().TempDir(), nil)
		_, err := a.P2P().ListInvites(ctx)
		var me *p2papi.ModeError
		Expect(errors.As(err, &me)).To(BeTrue())
	})
})

// failingP2P is a service whose invite list fails with err.
type failingP2P struct {
	p2papi.Service
	err error
}

func (f failingP2P) ListInvites(context.Context) ([]p2papi.InviteView, error) { return nil, f.err }

func runtimeFile(f reflect.Value) (string, int) {
	fn := runtime.FuncForPC(f.Pointer())
	return fn.FileLine(fn.Entry())
}

func p2pOnlyForTest(a *Application) http.Handler {
	only := echo.New()
	only.POST(redeemPath, p2papi.RedeemEndpoint(a.P2P()))
	return only
}
