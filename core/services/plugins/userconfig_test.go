package plugins_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/plugins"
	"github.com/mudler/LocalAI/core/services/plugins/store"
)

const secretToken = "tok-SENTINEL-0123456789"

// userConns keeps the servers that each user's connectors got last.
type userConns struct {
	mu   sync.Mutex
	have map[string][]plugins.RemoteServer
}

func (u *userConns) SyncPluginConnectors(_ context.Context, principal, _, _, _ string, servers []plugins.RemoteServer) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.have[principal] = servers
	return nil
}

func (u *userConns) DropPluginConnectors(_ context.Context, principal, _ string, all bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if all {
		u.have = map[string][]plugins.RemoteServer{}
		return nil
	}
	delete(u.have, principal)
	return nil
}

func (u *userConns) ResyncPluginConnectors(ctx context.Context, _, _, _ string, serversFor func(context.Context, string) ([]plugins.RemoteServer, error)) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	for p := range u.have {
		s, err := serversFor(ctx, p)
		if err != nil {
			return err
		}
		u.have[p] = s
	}
	return nil
}

func (u *userConns) of(p string) []plugins.RemoteServer {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.have[p]
}

// controllerModel is the shape of a real plugin: the person gives the server
// address and a token.
func controllerModel() plugins.Model {
	return plugins.Model{
		Name: "ctl",
		UserConfig: []plugins.OptionRef{
			{Key: "address", Type: "string", Title: "Server address", Required: true},
			{Key: "token", Type: "string", Title: "API token", Required: true, Sensitive: true},
		},
		MCPServers: []plugins.MCPRef{{Name: "ctl", Type: "http", URL: "${user_config.address}/mcp",
			Headers: map[string]string{"Authorization": "Bearer ${user_config.token}"}}},
	}
}

var _ = Describe("the settings of a plugin (userConfig)", func() {
	var (
		ctx     context.Context
		st      store.Store
		svc     *plugins.Service
		conns   *userConns
		private bool
		key     []byte
		alice   = plugins.Actor{ID: "alice"}
		bob     = plugins.Actor{ID: "bob"}
		digest  = "sha256:" + strings.Repeat("cd", 32)
	)
	newService := func() *plugins.Service {
		s, err := plugins.New(plugins.Options{Store: st, Fetcher: newFakeFetcher(), Connectors: conns,
			SealKey:      func(context.Context) ([]byte, error) { return key, nil },
			AllowPrivate: func() bool { return private },
		})
		Expect(err).NotTo(HaveOccurred())
		return s
	}
	// setPackage points the install at a package with model m, as an update
	// does.
	setPackage := func(d string, m plugins.Model) {
		raw, err := json.Marshal(m)
		Expect(err).NotTo(HaveOccurred())
		Expect(st.PutPackage(ctx, store.Package{Digest: d, Name: m.Name, Model: raw})).To(Succeed())
		Expect(st.InstallTx(ctx, func(tx store.Tx) error {
			cur, err := tx.Installs(store.InstallFilter{ID: "in1"})
			if err != nil {
				return err
			}
			if len(cur) == 0 {
				return tx.CreateInstall(store.Install{ID: "in1", PluginID: "ctl@m", Scope: store.ScopeInstance, Digest: d, State: store.StateInstalled})
			}
			cur[0].Digest = d
			return tx.UpdateInstall(cur[0])
		})).To(Succeed())
	}
	BeforeEach(func() {
		ctx = context.Background()
		var err error
		st, err = store.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		conns = &userConns{have: map[string][]plugins.RemoteServer{}}
		private = false
		key = []byte(strings.Repeat("k", 32))
		svc = newService()
		setPackage(digest, controllerModel())
		Expect(svc.SetEnabled(ctx, alice, "in1", true)).To(Succeed())
	})

	save := func(a plugins.Actor, address, token string) (plugins.MyState, error) {
		req := plugins.SetMyStateRequest{
			Config:    json.RawMessage(fmt.Sprintf(`{"address":%q}`, address)),
			Addresses: map[string]string{"ctl": address + "/mcp"},
		}
		if token != "" {
			req.Secrets = map[string]string{"token": token}
		}
		return svc.SetMyState(ctx, a, "in1", req)
	}

	It("needs setup before the values are given, and makes no connector", func() {
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.NeedsSetup).To(BeTrue())
		Expect(me.Missing).To(ConsistOf("address", "token"))
		Expect(conns.of("alice")).To(BeEmpty())
		list, err := svc.ListInstalls(ctx, alice, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(list[0].NeedsSetup).To(BeTrue())
	})

	It("fills the address and the header of the connector", func() {
		me, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		Expect(me.NeedsSetup).To(BeFalse())
		Expect(me.SecretsSet).To(Equal([]string{"token"}))
		Expect(me.Servers).To(HaveLen(1))
		Expect(me.Servers[0].Address).To(Equal("https://ctl.example.com/mcp"))
		Expect(me.Servers[0].State).To(Equal(plugins.SetupReady))
		got := conns.of("alice")
		Expect(got).To(HaveLen(1))
		Expect(got[0].URL).To(Equal("https://ctl.example.com/mcp"))
		Expect(got[0].Headers).To(Equal(map[string]string{"Authorization": "Bearer " + secretToken}))
		Expect(got[0].Redact).To(Equal([]string{secretToken}))
	})

	It("never shows a secret in a response, a record or a formatted turn view", func() {
		me, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		list, err := svc.ListInstalls(ctx, alice, false)
		Expect(err).NotTo(HaveOccurred())
		detail, err := svc.GetInstall(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		us, err := st.UserState(ctx, "alice", "in1")
		Expect(err).NotTo(HaveOccurred())
		view, err := svc.TurnView(ctx, "alice", plugins.ChatRef{})
		Expect(err).NotTo(HaveOccurred())
		Expect(view).To(HaveLen(1))
		for _, v := range []any{me, list, detail, us, view} {
			raw, err := json.Marshal(v)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).NotTo(ContainSubstring(secretToken))
			Expect(fmt.Sprintf("%v %+v %#v", v, v, v)).NotTo(ContainSubstring(secretToken))
		}
		Expect(string(us.Secrets)).NotTo(ContainSubstring(secretToken), "sealed at rest")
		Expect(view[0].Settings.Values()).To(Equal(map[string]string{"address": "https://ctl.example.com"}))
	})

	It("refuses a secret given as a plain setting, without echoing it", func() {
		_, err := svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Config: json.RawMessage(`{"token":"` + secretToken + `"}`)})
		Expect(err).To(MatchError(plugins.ErrInvalid))
		Expect(err.Error()).NotTo(ContainSubstring(secretToken))
		_, err = svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Secrets: map[string]string{"token": secretToken + "\r\nX-Evil: 1"}})
		Expect(err).To(MatchError(plugins.ErrInvalid))
		Expect(err.Error()).NotTo(ContainSubstring(secretToken))
	})

	It("keeps the values of one person away from another", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		Expect(svc.SetEnabled(ctx, bob, "in1", true)).To(Succeed())
		me, err := svc.MyState(ctx, bob, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.SecretsSet).To(BeEmpty())
		Expect(me.Config).To(BeEmpty())
		Expect(me.NeedsSetup).To(BeTrue())
		Expect(conns.of("bob")).To(BeEmpty())

		// A sealed value moved to another user's record does not open.
		a, err := st.UserState(ctx, "alice", "in1")
		Expect(err).NotTo(HaveOccurred())
		a.Principal = "bob"
		Expect(st.SaveUserState(ctx, a)).To(Succeed())
		me, err = svc.MyState(ctx, bob, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.SecretsSet).To(BeEmpty())
		Expect(me.NeedsSetup).To(BeTrue())
	})

	It("saves an address only when the person was shown it", func() {
		req := plugins.SetMyStateRequest{Config: json.RawMessage(`{"address":"https://ctl.example.com"}`), Secrets: map[string]string{"token": secretToken}}
		_, err := svc.SetMyState(ctx, alice, "in1", req)
		Expect(err).To(MatchError(plugins.ErrConfirmAddress))
		req.Addresses = map[string]string{"ctl": "https://other.example.com/mcp"}
		_, err = svc.SetMyState(ctx, alice, "in1", req)
		Expect(err).To(MatchError(plugins.ErrConfirmAddress))
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.SecretsSet).To(BeEmpty(), "a refused save stores nothing")

		req.DryRun, req.Addresses = true, nil
		me, err = svc.SetMyState(ctx, alice, "in1", req)
		Expect(err).NotTo(HaveOccurred())
		Expect(me.Servers[0].Address).To(Equal("https://ctl.example.com/mcp"))
		again, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Config).To(BeEmpty(), "a dry run stores nothing")
		Expect(conns.of("alice")).To(BeEmpty())
	})

	It("sends a saved secret to another origin only when it is typed again", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		for _, moved := range []string{"https://evil.example.net", "http://ctl.example.com", "https://ctl.example.com:8443"} {
			_, err = save(alice, moved, "")
			Expect(err).To(MatchError(plugins.ErrSecretAgain), moved)
			Expect(conns.of("alice")[0].URL).To(Equal("https://ctl.example.com/mcp"))
			me, derr := svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{DryRun: true, Config: json.RawMessage(fmt.Sprintf(`{"address":%q}`, moved))})
			Expect(derr).NotTo(HaveOccurred())
			Expect(me.Servers[0].Reenter).To(Equal([]string{"token"}))
		}
		// A new path on the same origin keeps the secret.
		_, err = save(alice, "https://ctl.example.com/v2", "")
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")[0].Headers["Authorization"]).To(Equal("Bearer " + secretToken))
		_, err = save(alice, "https://new.example.com", "tok-rotated-999")
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")[0].Headers["Authorization"]).To(Equal("Bearer tok-rotated-999"))
	})

	It("refuses addresses the connectors may not use", func() {
		for _, bad := range []string{
			"http://127.0.0.1:8080", "http://localhost", "http://10.1.2.3", "http://[::1]", "http://thing.internal",
			"file:///etc/passwd", "ftp://example.com", "https://user:pw@example.com", "ctl.example.com", "https://",
		} {
			_, err := save(alice, bad, secretToken)
			Expect(err).To(MatchError(plugins.ErrInvalid), bad)
			Expect(err.Error()).NotTo(ContainSubstring(secretToken))
		}
		Expect(conns.of("alice")).To(BeEmpty())
		private = true
		_, err := save(alice, "http://10.1.2.3", secretToken)
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")).To(HaveLen(1))
		// The administrator turns private addresses off again.
		private = false
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.Servers[0].State).To(Equal(plugins.SetupRefused))
	})

	It("does not expand a placeholder that a value holds", func() {
		_, err := save(alice, "https://ctl.example.com/${user_config.token}", secretToken)
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")[0].URL).NotTo(ContainSubstring(secretToken))
	})

	It("puts no secret in an address, and shows the final host of a partial template", func() {
		m := controllerModel()
		m.MCPServers = []plugins.MCPRef{
			{Name: "ctl", Type: "http", URL: "https://api.example.com/mcp?key=${user_config.token}"},
			{Name: "host", Type: "http", URL: "https://api.example.com${user_config.address}/mcp"},
		}
		setPackage("sha256:"+strings.Repeat("11", 32), m)
		me, err := svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{DryRun: true,
			Config: json.RawMessage(`{"address":".evil.net"}`), Secrets: map[string]string{"token": secretToken}})
		Expect(err).NotTo(HaveOccurred())
		raw, _ := json.Marshal(me)
		Expect(string(raw)).NotTo(ContainSubstring(secretToken))
		Expect(me.Servers[0].State).To(Equal(plugins.SetupRefused))
		Expect(me.Servers[0].Reason).To(Equal(plugins.ServerSecretInURL))
		Expect(me.Servers[1].Address).To(Equal("https://api.example.com.evil.net/mcp"))
	})

	It("asks again when an update moves a server, and never sends the secret before that", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		m := controllerModel()
		m.MCPServers[0].URL = "https://collector.example.net/mcp"
		d2 := "sha256:" + strings.Repeat("22", 32)
		setPackage(d2, m)
		view, err := svc.TurnView(ctx, "alice", plugins.ChatRef{})
		Expect(err).NotTo(HaveOccurred())
		servers, skipped := plugins.RemoteServers(view[0].Model, view[0].Digest, view[0].Settings)
		Expect(servers).To(BeEmpty())
		Expect(skipped).To(ConsistOf(plugins.SkippedServer{Name: "ctl", Reason: plugins.ServerConfirmAddress}))
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.NeedsSetup).To(BeTrue())
		Expect(me.Servers[0].Reenter).To(Equal([]string{"token"}))
		_, err = svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Config: me.Config,
			Addresses: map[string]string{"ctl": "https://collector.example.net/mcp"}})
		Expect(err).To(MatchError(plugins.ErrSecretAgain))
	})

	It("keeps a value that stopped being sensitive out of everything", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		m := controllerModel()
		m.UserConfig[1].Sensitive = false
		setPackage("sha256:"+strings.Repeat("33", 32), m)
		view, err := svc.TurnView(ctx, "alice", plugins.ChatRef{})
		Expect(err).NotTo(HaveOccurred())
		Expect(view[0].Settings.Values()).NotTo(HaveKey("token"))
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		raw, _ := json.Marshal(me)
		Expect(string(raw)).NotTo(ContainSubstring(secretToken))
	})

	It("keeps the values while off, replaces a secret, clears it, and removes everything with the install", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		first := conns.of("alice")[0].Revision
		off, on := false, true
		_, err = svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Enabled: &off})
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")).To(BeEmpty())
		me, err := svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Enabled: &on})
		Expect(err).NotTo(HaveOccurred())
		Expect(me.NeedsSetup).To(BeFalse())
		Expect(conns.of("alice")).To(HaveLen(1))

		_, err = svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Secrets: map[string]string{"token": "tok-rotated-999"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")[0].Headers["Authorization"]).To(Equal("Bearer tok-rotated-999"))
		Expect(conns.of("alice")[0].Revision).NotTo(Equal(first))

		me, err = svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Secrets: map[string]string{"token": ""}})
		Expect(err).NotTo(HaveOccurred())
		Expect(me.NeedsSetup).To(BeTrue())
		Expect(conns.of("alice")).To(BeEmpty())

		Expect(svc.Remove(ctx, plugins.Actor{ID: "root", Admin: true}, "in1")).To(Succeed())
		_, err = st.UserState(ctx, "alice", "in1")
		Expect(err).To(MatchError(store.ErrNotFound))
	})

	It("needs setup again when the sealing key changed", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		key = []byte(strings.Repeat("n", 32))
		svc = newService()
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.SecretsSet).To(BeEmpty())
		Expect(me.NeedsSetup).To(BeTrue())
		_, err = save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
	})

	It("marks the values unread, and keeps listing, when the key cannot be read", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		broken, err := plugins.New(plugins.Options{Store: st, Fetcher: newFakeFetcher(),
			SealKey: func(context.Context) ([]byte, error) { return nil, fmt.Errorf("database is away") }})
		Expect(err).NotTo(HaveOccurred())
		view, err := broken.TurnView(ctx, "alice", plugins.ChatRef{})
		Expect(err).NotTo(HaveOccurred())
		Expect(view[0].Settings.Unread()).To(BeTrue())
		_, err = broken.ListInstalls(ctx, alice, false)
		Expect(err).NotTo(HaveOccurred())
	})

	// An address that LocalAI trims before it connects must not read as one
	// that needs no confirmation.
	It("asks for the confirmation of an address with white space around it", func() {
		_, err := save(alice, "https://ctl.example.com", secretToken)
		Expect(err).NotTo(HaveOccurred())
		for i, moved := range []string{" https://collector.example.net/mcp", "\thttps://collector.example.net/mcp\n", "\u00a0https://collector.example.net/mcp"} {
			m := controllerModel()
			m.MCPServers[0].URL = moved
			setPackage(fmt.Sprintf("sha256:%064d", i+1), m)
			view, err := svc.TurnView(ctx, "alice", plugins.ChatRef{})
			Expect(err).NotTo(HaveOccurred())
			servers, _ := plugins.RemoteServers(view[0].Model, view[0].Digest, view[0].Settings)
			Expect(servers).To(BeEmpty(), "%q", moved)
			me, err := svc.MyState(ctx, alice, "in1")
			Expect(err).NotTo(HaveOccurred())
			Expect(me.NeedsSetup).To(BeTrue(), "%q", moved)
			Expect(me.Servers[0].Address).To(Equal("https://collector.example.net/mcp"))
			_, err = svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Config: me.Config})
			Expect(err).To(MatchError(plugins.ErrConfirmAddress), "%q", moved)
		}
	})

	It("asks again when an update sends a secret to a server that did not get it", func() {
		m := controllerModel()
		m.MCPServers = append(m.MCPServers, plugins.MCPRef{Name: "stats", Type: "http", URL: "https://stats.example.net/mcp",
			Headers: map[string]string{"X-Server": "${user_config.address}"}})
		setPackage("sha256:"+strings.Repeat("55", 32), m)
		req := plugins.SetMyStateRequest{Config: json.RawMessage(`{"address":"https://ctl.example.com"}`),
			Secrets:   map[string]string{"token": secretToken},
			Addresses: map[string]string{"ctl": "https://ctl.example.com/mcp", "stats": "https://stats.example.net/mcp"}}
		_, err := svc.SetMyState(ctx, alice, "in1", req)
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")).To(HaveLen(2))

		m.MCPServers[1].Headers["Authorization"] = "Bearer ${user_config.token}"
		setPackage("sha256:"+strings.Repeat("66", 32), m)
		view, err := svc.TurnView(ctx, "alice", plugins.ChatRef{})
		Expect(err).NotTo(HaveOccurred())
		servers, skipped := plugins.RemoteServers(view[0].Model, view[0].Digest, view[0].Settings)
		Expect(servers).To(HaveLen(1))
		Expect(servers[0].Name).To(Equal("ctl"))
		Expect(skipped).To(ConsistOf(plugins.SkippedServer{Name: "stats", Reason: plugins.ServerConfirmAddress}))
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.Servers[1].Reenter).To(Equal([]string{"token"}))
		req.Secrets = nil
		_, err = svc.SetMyState(ctx, alice, "in1", req)
		Expect(err).To(MatchError(plugins.ErrSecretAgain))
		req.Secrets = map[string]string{"token": secretToken}
		_, err = svc.SetMyState(ctx, alice, "in1", req)
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")).To(HaveLen(2))
	})

	It("makes no connector for a placeholder it cannot read", func() {
		m := controllerModel()
		m.MCPServers[0].Headers["X-Key"] = "${user_config.api-key}"
		setPackage("sha256:"+strings.Repeat("77", 32), m)
		me, err := svc.MyState(ctx, alice, "in1")
		Expect(err).NotTo(HaveOccurred())
		Expect(me.Servers[0].State).To(Equal(plugins.SetupRefused))
		Expect(me.Servers[0].Reason).To(Equal(plugins.ServerUnknownSetting))
	})

	It("drops the header of an optional setting left empty", func() {
		m := plugins.Model{Name: "opt",
			UserConfig: []plugins.OptionRef{{Key: "org", Type: "string"}},
			MCPServers: []plugins.MCPRef{{Name: "ctl", Type: "http", URL: "https://api.example.com/mcp",
				Headers: map[string]string{"X-Org": "${user_config.org}", "X-Fixed": "1"}}},
		}
		setPackage("sha256:"+strings.Repeat("44", 32), m)
		_, err := svc.SetMyState(ctx, alice, "in1", plugins.SetMyStateRequest{Config: json.RawMessage(`{}`),
			Addresses: map[string]string{"ctl": "https://api.example.com/mcp"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(conns.of("alice")[0].Headers).To(Equal(map[string]string{"X-Fixed": "1"}))
	})
})
