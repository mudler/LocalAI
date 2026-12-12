package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/config"
	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// statesRelays is a relay manager that only lists relays and counts resyncs.
type statesRelays struct {
	relayManager
	list     []p2papi.Relay
	resynced atomic.Int32
}

func (s *statesRelays) List() []p2papi.Relay { return s.list }
func (s *statesRelays) Resync()              { s.resynced.Add(1) }
func (s *statesRelays) Close() error         { return nil }

// storeRelays is a relay manager that keeps its list through saveP2PRelays, as
// the real one does through its store, so that Add and Remove change the list
// the way the relay API does.
type storeRelays struct {
	statesRelays
	a  *Application
	rt *p2pRuntime
}

func (s *storeRelays) Add(_ context.Context, addr, label, _ string) (p2papi.Relay, error) {
	ai, err := p2pnet.ParsePeerAddr(addr)
	if err != nil {
		return p2papi.Relay{}, err
	}
	var next []config.P2PRelay
	for _, r := range s.a.p2pRelays() {
		if r.ID != ai.ID.String() {
			next = append(next, r)
		}
	}
	next = append(next, config.P2PRelay{ID: ai.ID.String(), Addr: addr, Label: label})
	return p2papi.Relay{ID: ai.ID.String()}, s.rt.saveManagedRelays(next)
}

func (s *storeRelays) Remove(_ context.Context, id string) error {
	var next []config.P2PRelay
	for _, r := range s.a.p2pRelays() {
		if r.ID != id {
			next = append(next, r)
		}
	}
	return s.rt.saveManagedRelays(next)
}

var _ = DescribeTable("the host of a relay address",
	func(addr, want string) {
		got, ok := relayAddrHost(addr)
		if want == "" {
			Expect(ok).To(BeFalse(), "got %q", got)
			return
		}
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(want))
	},
	Entry("a dns4 name", "/dns4/relay.example.test/tcp/4001", "relay.example.test"),
	Entry("a dns name", "/dns/relay.example.test/tcp/4001/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp", "relay.example.test"),
	Entry("an ip4 address", "/ip4/127.0.0.1/udp/4001/quic-v1", "127.0.0.1"),
	Entry("an ip6 address", "/ip6/::1/tcp/4001", "[::1]"),
	Entry("upper case is the same host", "/dns4/Relay.Example.Test/tcp/4001", "relay.example.test"),
	Entry("punycode in ASCII form", "/dns4/xn--bcher-kva.example.test/tcp/4001", "xn--bcher-kva.example.test"),
	Entry("a dns name before an ip", "/dns4/a.example.test/ip4/1.2.3.4/tcp/4001", ""),
	Entry("an ip before a dns name", "/ip4/1.2.3.4/dns4/a.example.test/tcp/4001", ""),
	Entry("two names", "/dns4/a.example.test/dns6/b.example.test/tcp/4001", ""),
	Entry("a circuit address", "/ip4/1.2.3.4/tcp/4001/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp/p2p-circuit", ""),
	Entry("a circuit address with no host before it", "/p2p-circuit/dns4/a.example.test/tcp/4001", ""),
	Entry("a trailing dot", "/dns4/relay.example.test./tcp/4001", ""),
	Entry("dnsaddr", "/dnsaddr/relay.example.test", ""),
	Entry("no host at all", "/tcp/4001", ""),
	Entry("not an address", "relay.example.test", ""),
)

var _ = Describe("relay operations of an add-on", func() {
	const (
		id      = "fixture-distro"
		token   = "enrol-s3cret-token"
		relayID = "12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN"
		otherID = "12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"
		relayAt = "/dns4/relay.example.test/tcp/4001/p2p/" + relayID
		otherAt = "/dns4/elsewhere.example.test/tcp/4001/p2p/" + otherID
	)
	var (
		a        *Application
		owner    *fakeCredentialOwner
		logs     *syncBuffer
		data     string
		restarts atomic.Int32
		// gate holds a restart open while it is not closed.
		gate  chan struct{}
		serve func(op, args string) (int, string)
		// fakeStart is set below; the restart hook calls it.
		fakeStart func()
	)

	// fakeStart does what a start does for the relay tokens, on the runtime
	// that runs (the restart hook keeps it): its relay manager is built on the
	// list as it is now.
	fakeStart = func() {
		rt, _ := a.p2p().runtime()
		a.p2p().setAppliedRelays(rt, a.p2pRelays())
	}

	// open starts an application whose add-on holds the operations of ops.
	open := func(ops ...string) {
		logs = &syncBuffer{}
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), xlog.LogLevel("debug")))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
		previous := credentials.Default()
		DeferCleanup(func() { credentials.SetDefault(previous) })

		data = realTempDir()
		root := filepath.Join(data, "addons")
		Expect(os.MkdirAll(root, 0700)).To(Succeed())
		entry := config.AddonPreinstallEntry{ID: id, CredentialHosts: []string{"relay.example.test", "relay2.example.test"},
			Library: config.AddonPreinstallLibrary{ID: "fixture", URL: "oci://registry.example/addons:latest", Issuer: "https://issuer.invalid", Identity: "builder@example.invalid"}}
		a = newP2PTestApp("connect", data, nil)
		c := a.applicationConfig
		c.Addons = config.AddonConfig{Enabled: true, InstanceID: "owner", OwnerID: "owner", Root: root}
		c.AddonHostOps = map[string][]string{id: ops}
		c.AddonPreinstall = config.AddonPreinstall{SchemaVersion: 1, Addons: []config.AddonPreinstallEntry{entry}}
		c.AddonHostUIGrantsWithoutAuth = true
		c.DynamicConfigsDir = filepath.Join(data, "configuration")
		Expect(os.MkdirAll(c.DynamicConfigsDir, 0700)).To(Succeed())
		a.openAddonHostGrants(root)
		DeferCleanup(func() { _ = a.addonGrants.store.Close() })
		l := entry.Library
		owner = &fakeCredentialOwner{pkg: hostops.Package{Library: packages.LibraryIdentity(l.ID, l.URL, l.Channel, l.Issuer, l.Identity), Key: "signer:a", CredentialHosts: "relay.example.test"}}
		a.openAddonCredentials(owner, nil)
		Expect(a.addonCredentials).NotTo(BeNil())

		restarts.Store(0)
		gate = make(chan struct{})
		close(gate)
		a.p2p().restartHook = func() error { restarts.Add(1); <-gate; fakeStart(); return nil }
		Expect(a.StartP2PNet()).To(Succeed())

		broker := hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		Expect(a.registerAddonP2POps(broker)).To(Succeed())
		h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(a.addonAuthority(), owner.pkg), 1, "inc")
		serve = func(op, args string) (int, string) {
			body, err := json.Marshal(contract.HostRequest{OperationID: "background", Op: op, Arguments: json.RawMessage(args)})
			Expect(err).NotTo(HaveOccurred())
			req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
			req.Header.Set(contract.HostCredentialHeader, "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			out, err := io.ReadAll(rec.Result().Body)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(out)).NotTo(ContainSubstring(token))
			return rec.Code, string(out)
		}
	}
	setList := `{"relays":[{"addr":"` + relayAt + `","label":"main"},{"addr":"` + otherAt + `"}]}`
	tokenArgs := func(rid string) string { return `{"relayId":"` + rid + `","enrolmentToken":"` + token + `"}` }
	setToken := func(rid string) (int, string) { return serve("p2p.relays.credential.set", tokenArgs(rid)) }
	succeed := func(op, args string) {
		status, body := serve(op, args)
		ExpectWithOffset(1, status).To(Equal(http.StatusOK), body)
	}
	// source is the credential source of the relay manager of the runtime that
	// runs now.
	source := func() p2pCredentialSource {
		rt, _ := a.p2p().runtime()
		return p2pCredentialSource{a: a, rt: rt}
	}
	// setRelays replaces the list and waits for the restart that follows.
	setRelays := func(args string) {
		succeed("p2p.relays.set", args)
		EventuallyWithOffset(1, a.p2p().relaysPending).Should(BeFalse())
	}
	auditLog := func() string {
		b, err := os.ReadFile(filepath.Join(data, "addons", addonHostGrantsAudit))
		Expect(err).NotTo(HaveOccurred())
		return string(b)
	}

	Context("without the grant", func() {
		It("refuses every operation as unknown, and changes nothing", func() {
			open("credentials.")
			for op, args := range map[string]string{
				"p2p.relays.set":               setList,
				"p2p.relays.credential.set":    `{"relayId":"` + relayID + `","enrolmentToken":"` + token + `"}`,
				"p2p.relays.credential.delete": `{"relayId":"` + relayID + `"}`,
				"p2p.status":                   `{}`,
			} {
				status, body := serve(op, args)
				Expect(status).To(Equal(http.StatusForbidden), op)
				Expect(body).To(ContainSubstring("unknown_op"), op)
			}
			Expect(a.p2pRelays()).To(BeEmpty())
			Expect(restarts.Load()).To(BeZero())
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
		})
	})

	Context("with the grant", func() {
		BeforeEach(func() { open("p2p.") })

		It("replaces the relay list, restarts the host once and audits it", func() {
			status, body := serve("p2p.relays.set", setList)
			Expect(status).To(Equal(http.StatusOK), body+logs.String())
			Expect(a.p2pRelays()).To(Equal([]config.P2PRelay{
				{ID: relayID, Addr: relayAt, Label: "main"},
				{ID: otherID, Addr: otherAt},
			}))
			Eventually(restarts.Load).Should(Equal(int32(1)))
			// The same list again changes nothing and restarts nothing.
			status, _ = serve("p2p.relays.set", setList)
			Expect(status).To(Equal(http.StatusOK))
			Consistently(restarts.Load, "300ms").Should(Equal(int32(1)))
			Expect(auditLog()).To(ContainSubstring("p2p-relays-set"))
			// It is kept in the settings file, so a restart of the server has it.
			persisted, err := a.applicationConfig.ReadPersistedSettings()
			Expect(err).NotTo(HaveOccurred())
			Expect(persisted.P2PRelays).NotTo(BeNil())
			Expect(*persisted.P2PRelays).To(HaveLen(2))
		})

		It("refuses a list with a bad or repeated address", func() {
			status, _ := serve("p2p.relays.set", `{"relays":[{"addr":"/ip4/192.0.2.1/tcp/4001"}]}`)
			Expect(status).To(Equal(http.StatusBadRequest))
			status, _ = serve("p2p.relays.set", `{"relays":[{"addr":"`+relayAt+`"},{"addr":"`+relayAt+`"}]}`)
			Expect(status).To(Equal(http.StatusBadRequest))
			Expect(a.p2pRelays()).To(BeEmpty())
			Expect(restarts.Load()).To(BeZero())
		})

		It("yields to a relay list the operator set at start", func() {
			a.applicationConfig.P2PRelayOverrides = []string{"none"}
			status, body := serve("p2p.relays.set", setList)
			Expect(status).To(Equal(http.StatusConflict), body)
			Expect(body).To(ContainSubstring("precedence"))
			Expect(a.p2pRelays()).To(BeEmpty())
			Expect(restarts.Load()).To(BeZero())
		})

		It("keeps a token for a relay of a host the deployment named, and hands it to the relay manager only", func() {
			setRelays(setList)
			status, body := setToken(relayID)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(`"present":true`))

			got, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(token))
			_, ok = source().RelayCredential(context.Background(), otherID)
			Expect(ok).To(BeFalse())
			// It is no registry credential.
			_, found := credentials.Default().Match("https://relay.example.test/v2/")
			Expect(found).To(BeFalse())
			stored, err := os.ReadFile(filepath.Join(data, addonCredentialsFile))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(stored)).NotTo(BeEmpty())

			Expect(auditLog()).To(ContainSubstring("p2p-credential-set"))
			Expect(auditLog()).NotTo(ContainSubstring(token))
			Expect(logs.String()).NotTo(ContainSubstring(token))
			persisted, err := a.applicationConfig.ReadPersistedSettings()
			Expect(err).NotTo(HaveOccurred())
			raw, _ := json.Marshal(persisted)
			Expect(string(raw)).NotTo(ContainSubstring(token))
		})

		It("refuses a token for a relay whose host the add-on was not granted", func() {
			setRelays(setList)
			status, body := setToken(otherID)
			Expect(status).To(Equal(http.StatusForbidden), body)
			_, ok := source().RelayCredential(context.Background(), otherID)
			Expect(ok).To(BeFalse())
			Expect(logs.String()).NotTo(ContainSubstring(token))
			// A relay the server does not list is no relay at all.
			status, _ = setToken("12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm")
			Expect(status).To(Equal(http.StatusNotFound))
		})

		It("returns the relay to the no-credential behaviour when the token is deleted", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			status, body := serve("p2p.relays.credential.delete", `{"relayId":"`+relayID+`"}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(`"present":false`))
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
			Expect(auditLog()).To(ContainSubstring("p2p-credential-delete"))
		})

		It("stops handing out the token once the add-on is gone or loses the grant", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			owner.sync(map[string]managedcreds.Installed{})
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
		})

		It("tells the relay manager to enrol again after a change of the token", func() {
			setRelays(setList)
			rt, _ := a.p2p().runtime()
			rm := &statesRelays{}
			rt.relays = rm
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Expect(rm.resynced.Load()).To(Equal(int32(1)))
		})

		It("answers the peer ID and the state of each relay, and whether a token is held", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			rt, _ := a.p2p().runtime()
			rt.relays = &statesRelays{list: []p2papi.Relay{
				{ID: relayID, Label: "main", State: "in_sync"},
				{ID: otherID, State: "no_tokens"},
			}}
			status, body := serve("p2p.status", `{}`)
			Expect(status).To(Equal(http.StatusOK), body)
			var got struct {
				Result struct {
					PeerID string `json:"peerId"`
					Relays []struct {
						ID         string `json:"id"`
						State      string `json:"state"`
						Credential struct {
							Present   bool   `json:"present"`
							ChangedAt string `json:"changedAt"`
						} `json:"credential"`
					} `json:"relays"`
				} `json:"result"`
			}
			Expect(json.Unmarshal([]byte(body), &got)).To(Succeed())
			Expect(got.Result.PeerID).To(Equal(rt.host.ID().String()))
			Expect(got.Result.Relays).To(HaveLen(2))
			Expect(got.Result.Relays[0].State).To(Equal("in_sync"))
			Expect(got.Result.Relays[0].Credential.Present).To(BeTrue())
			Expect(got.Result.Relays[0].Credential.ChangedAt).NotTo(BeEmpty())
			Expect(got.Result.Relays[1].State).To(Equal("no_tokens"))
			Expect(got.Result.Relays[1].Credential.Present).To(BeFalse())
			Expect(strings.Count(body, token)).To(BeZero())
		})

		It("drops a token and sends nothing when the relay moves to another host", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			moved := `{"relays":[{"addr":"/dns4/other.example.test/tcp/4001/p2p/` + relayID + `"}]}`
			succeed("p2p.relays.set", moved)
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
			Expect(a.addonCredentials.RelayStatusFor(id, "signer:a")).To(BeEmpty(), "the rule is gone, not only unused")
			// Back at the granted host, the old token does not come back.
			setRelays(setList)
			_, ok = source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
		})

		It("sends nothing for a relay at another host even before the rules are reconciled", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			// The list changes behind the operation (the relay API, the settings file).
			a.applicationConfig.P2P.Relays = []config.P2PRelay{{ID: relayID, Addr: "/dns4/other.example.test/tcp/4001/p2p/" + relayID}}
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
		})

		It("removes the token of a relay that left the list", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			succeed("p2p.relays.set", `{"relays":[{"addr":"`+otherAt+`"}]}`)
			Expect(a.addonCredentials.RelayStatusFor(id, "signer:a")).To(BeEmpty())
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
		})

		It("keeps the token of a relay whose host did not change", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			succeed("p2p.relays.set", `{"relays":[{"addr":"`+relayAt+`","label":"renamed"}]}`)
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeTrue())
		})

		It("changes nothing when the list cannot be kept, and does not restart", func() {
			setRelays(setList)
			Eventually(restarts.Load).Should(Equal(int32(1)))
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			before := a.p2pRelays()
			a.applicationConfig.DynamicConfigsDir = filepath.Join(data, "missing")
			status, _ := serve("p2p.relays.set", `{"relays":[{"addr":"`+relayAt+`"}]}`)
			Expect(status).NotTo(Equal(http.StatusOK))
			Expect(a.p2pRelays()).To(Equal(before), "memory keeps the list the disk has")
			Consistently(restarts.Load, "300ms").Should(Equal(int32(1)))
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeTrue(), "the token stays too")
			Expect(auditLog()).To(ContainSubstring("failed"))
		})

		It("records how many relays a call replaces, and no address", func() {
			setRelays(setList)
			succeed("p2p.relays.set", `{"relays":[{"addr":"`+relayAt+`"}]}`)
			log := auditLog()
			Expect(log).To(ContainSubstring("replace 0 relays with 2"))
			Expect(log).To(ContainSubstring("replace 2 relays with 1"))
			Expect(log).NotTo(ContainSubstring("example.test"))
		})

		It("serves no token while a restart for a new list is pending, then serves it to the new run", func() {
			rt, _ := a.p2p().runtime()
			rm := &statesRelays{}
			rt.relays = rm
			setRelays(setList)
			Eventually(restarts.Load).Should(Equal(int32(1)))
			Eventually(func() int32 { return rm.resynced.Load() }).Should(BeNumerically(">=", 1))
			Eventually(a.p2p().relaysPending).Should(BeFalse())

			// The restart of the next list is held open: the running manager
			// still dials the old address.
			gate = make(chan struct{})
			moved := `{"relays":[{"addr":"/dns4/relay2.example.test/tcp/4001/p2p/` + relayID + `"}]}`
			succeed("p2p.relays.set", moved)
			Eventually(restarts.Load).Should(Equal(int32(2)))
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse(), "the old manager must not get a token for the new host")
			before := rm.resynced.Load()

			close(gate)
			Eventually(func() bool { _, ok := source().RelayCredential(context.Background(), relayID); return ok }).Should(BeTrue())
			Eventually(func() int32 { return rm.resynced.Load() }).Should(BeNumerically(">", before))
		})

		// share makes the application answer the relay API as in mode share,
		// with a manager that keeps its list the way the real one does.
		share := func() (p2pService, *storeRelays) {
			rt, _ := a.p2p().runtime()
			rm := &storeRelays{a: a, rt: rt}
			rt.relays = rm
			a.p2p().mu.Lock()
			a.p2p().mode = config.P2PModeShare
			a.p2p().mu.Unlock()
			return p2pService{a.p2p()}, rm
		}
		granted := func() bool { _, ok := source().RelayCredential(context.Background(), relayID); return ok }
		movedAt := "/dns4/relay2.example.test/tcp/4001/p2p/" + relayID

		It("serves no token while a restart after the relay API added a relay is pending", func() {
			svc, rm := share()
			setRelays(setList)
			Eventually(a.p2p().relaysPending).Should(BeFalse())
			gate = make(chan struct{})
			_, err := svc.AddRelay(context.Background(), movedAt, "", "")
			Expect(err).NotTo(HaveOccurred())
			Eventually(restarts.Load).Should(Equal(int32(2)))
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Expect(granted()).To(BeFalse(), "the old manager must not get a token for the new host")
			before := rm.resynced.Load()
			close(gate)
			Eventually(granted).Should(BeTrue())
			Eventually(func() int32 { return rm.resynced.Load() }).Should(BeNumerically(">", before))
		})

		It("serves no token while a restart after the relay API removed a relay is pending", func() {
			svc, _ := share()
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Eventually(granted).Should(BeTrue())
			gate = make(chan struct{})
			Expect(svc.RemoveRelay(context.Background(), otherID)).To(Succeed())
			Eventually(restarts.Load).Should(Equal(int32(2)))
			Expect(granted()).To(BeFalse())
			close(gate)
			Eventually(granted).Should(BeTrue())
		})

		It("gates a list saved by the peer identity path until a start has read it", func() {
			Expect(a.saveP2PRelays([]config.P2PRelay{{ID: relayID, Addr: relayAt}})).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeTrue())
			// No restart follows that path by itself: the start that read the
			// list adopts it.
			Expect(a.RestartP2PNet()).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeFalse())
		})

		It("keeps the tokens gated when the list changes while a start is under way", func() {
			// A real start, held open after it read the list and before the
			// host exists.
			Expect(a.saveP2PRelays([]config.P2PRelay{{ID: relayID, Addr: relayAt}})).To(Succeed())
			Expect(a.RestartP2PNet()).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeFalse())
			reading, release := make(chan struct{}), make(chan struct{})
			newHost := a.p2p().newHost
			a.p2p().newHost = func(ctx context.Context, pc p2pnet.Config) (*p2pnet.Host, error) {
				close(reading)
				<-release
				return newHost(ctx, pc)
			}
			done := make(chan error, 1)
			go func() { done <- a.RestartP2PNet() }()
			Eventually(reading).Should(BeClosed())
			// The list moves after the start copied it: the start that
			// finishes runs on the old address.
			Expect(a.saveP2PRelays([]config.P2PRelay{{ID: relayID, Addr: movedAt}})).To(Succeed())
			close(release)
			Eventually(done).Should(Receive(BeNil()))
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Expect(a.p2p().relaysPending()).To(BeTrue(), "the host runs on the list it copied, not on the new one")
			Expect(granted()).To(BeFalse())
			// A start that adopted the new list lowers the gate.
			a.p2p().newHost = newHost
			Expect(a.RestartP2PNet()).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeFalse())
			Expect(granted()).To(BeTrue())
		})

		It("gates a list the settings API changed until the host restarts on it", func() {
			setRelays(setList)
			// The settings code writes the list in place and only then asks
			// for the restart (or fails before it asks).
			moved := []config.P2PRelay{{ID: relayID, Addr: movedAt}}
			a.applicationConfig.ApplyRuntimeSettings(&config.RuntimeSettings{P2PRelays: &moved})
			Expect(a.p2pRelays()).To(Equal(moved))
			Expect(a.p2p().relaysPending()).To(BeTrue())
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Consistently(granted, "200ms").Should(BeFalse(), "the running manager dials the old address")
			Expect(a.RestartP2PNet()).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeFalse())
			Expect(granted()).To(BeTrue())
		})

		It("gates the next change after a list that could not be kept", func() {
			setRelays(setList)
			a.applicationConfig.DynamicConfigsDir = filepath.Join(data, "missing")
			status, _ := serve("p2p.relays.set", `{"relays":[{"addr":"`+relayAt+`"}]}`)
			Expect(status).NotTo(Equal(http.StatusOK))
			Expect(a.p2p().relaysPending()).To(BeFalse(), "nothing changed, nothing is pending")
			// The start that read the list before the failure ends now: the
			// list it runs on is still the list.
			fakeStart()
			Expect(a.p2p().relaysPending()).To(BeFalse())
			a.applicationConfig.DynamicConfigsDir = filepath.Join(data, "configuration")
			gate = make(chan struct{})
			succeed("p2p.relays.set", `{"relays":[{"addr":"`+movedAt+`"}]}`)
			Expect(a.p2p().relaysPending()).To(BeTrue())
			close(gate)
			Eventually(a.p2p().relaysPending).Should(BeFalse())
		})

		It("does not gate after a restart on a list that did not change", func() {
			Expect(a.saveP2PRelays([]config.P2PRelay{{ID: relayID, Addr: relayAt}})).To(Succeed())
			Expect(a.RestartP2PNet()).To(Succeed())
			Expect(a.RestartP2PNet()).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeFalse())
			// The same list saved again, or with another label only, changes
			// nothing the host dials.
			Expect(a.saveP2PRelays([]config.P2PRelay{{ID: relayID, Addr: relayAt, Label: "renamed"}})).To(Succeed())
			Expect(a.p2p().relaysPending()).To(BeFalse())
		})

		It("serves no token while P2P does not run", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Expect(granted()).To(BeTrue())
			a.StopP2PNet()
			Expect(a.p2p().relaysPending()).To(BeTrue())
		})

		It("serves no token to a manager whose own list moved away from the one it started with", func() {
			svc, _ := share()
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Expect(granted()).To(BeTrue())
			gate = make(chan struct{})
			// The running manager drops the relay and takes it back at another
			// address; then the list returns to the one it started with.
			Expect(svc.RemoveRelay(context.Background(), relayID)).To(Succeed())
			_, err := svc.AddRelay(context.Background(), movedAt, "", "")
			Expect(err).NotTo(HaveOccurred())
			status, body := serve("p2p.relays.set", setList)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(a.p2pRelays()).To(HaveLen(2))
			Expect(granted()).To(BeFalse(), "the manager still holds the moved address")
			close(gate)
			Eventually(granted).Should(BeTrue())
		})

		It("serves no token to a manager that is not the one of the running host", func() {
			setRelays(setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			old := source()
			Expect(a.RestartP2PNet()).To(Succeed())
			_, ok := old.RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
			Expect(granted()).To(BeTrue())
		})

		It("serves no token after a restart that failed, until a restart succeeds", func() {
			failing := true
			a.p2p().restartHook = func() error {
				restarts.Add(1)
				if failing {
					return errors.New("start failed")
				}
				fakeStart()
				return nil
			}
			succeed("p2p.relays.set", setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Eventually(restarts.Load).Should(Equal(int32(1)))
			Consistently(func() bool { _, ok := source().RelayCredential(context.Background(), relayID); return ok }, "300ms").Should(BeFalse())
			failing = false
			a.p2p().restartForRelays()
			Eventually(func() bool { _, ok := source().RelayCredential(context.Background(), relayID); return ok }).Should(BeTrue())
		})

		It("has the relay manager enrol again after the restart for a new list", func() {
			rt, _ := a.p2p().runtime()
			rm := &statesRelays{}
			rt.relays = rm
			setRelays(setList)
			// A token set while the host restarts is read by the new run.
			Eventually(func() int32 { return rm.resynced.Load() }).Should(BeNumerically(">=", 1))
		})

		It("answers unavailable for the status while P2P does not run", func() {
			a.StopP2PNet()
			status, _ := serve("p2p.status", `{}`)
			Expect(status).To(Equal(http.StatusServiceUnavailable))
		})
	})
})
