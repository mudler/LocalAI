package application

import (
	"bytes"
	"context"
	"encoding/json"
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
		serve    func(op, args string) (int, string)
	)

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
		entry := config.AddonPreinstallEntry{ID: id, CredentialHosts: []string{"relay.example.test"},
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
		a.p2p().restartHook = func() error { restarts.Add(1); return nil }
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
	source := func() p2pCredentialSource { return p2pCredentialSource{a} }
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
			succeed("p2p.relays.set", setList)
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
			succeed("p2p.relays.set", setList)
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
			succeed("p2p.relays.set", setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			status, body := serve("p2p.relays.credential.delete", `{"relayId":"`+relayID+`"}`)
			Expect(status).To(Equal(http.StatusOK), body)
			Expect(body).To(ContainSubstring(`"present":false`))
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
			Expect(auditLog()).To(ContainSubstring("p2p-credential-delete"))
		})

		It("stops handing out the token once the add-on is gone or loses the grant", func() {
			succeed("p2p.relays.set", setList)
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			owner.sync(map[string]managedcreds.Installed{})
			_, ok := source().RelayCredential(context.Background(), relayID)
			Expect(ok).To(BeFalse())
		})

		It("tells the relay manager to enrol again after a change of the token", func() {
			succeed("p2p.relays.set", setList)
			rt, _ := a.p2p().runtime()
			rm := &statesRelays{}
			rt.relays = rm
			succeed("p2p.relays.credential.set", tokenArgs(relayID))
			Expect(rm.resynced.Load()).To(Equal(int32(1)))
		})

		It("answers the peer ID and the state of each relay, and whether a token is held", func() {
			succeed("p2p.relays.set", setList)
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

		It("answers unavailable for the status while P2P does not run", func() {
			a.StopP2PNet()
			status, _ := serve("p2p.status", `{}`)
			Expect(status).To(Equal(http.StatusServiceUnavailable))
		})
	})
})
