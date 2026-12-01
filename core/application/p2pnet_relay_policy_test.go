package application

import (
	"context"
	"slices"
	"testing"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
)

func TestSelectedRelayPeers(t *testing.T) {
	const id = "12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"
	const suffix = "/p2p/" + id
	tcp := "/dns4/relay.localai.io/tcp/4001" + suffix
	quic := "/dns4/relay.localai.io/udp/4001/quic-v1" + suffix
	for _, test := range []struct {
		name      string
		overrides []string
		config    []config.P2PRelay
		want      []string
		bad       bool
	}{
		{name: "default", want: []string{tcp, quic}},
		{name: "managed", config: []config.P2PRelay{{Addr: quic}}, want: []string{quic}},
		{name: "override shadows invalid config", overrides: []string{quic, tcp}, config: []config.P2PRelay{{Addr: "invalid"}}, want: []string{quic, tcp}},
		{name: "direct only", overrides: []string{"none"}, config: []config.P2PRelay{{Addr: tcp}}},
		{name: "mixed", overrides: []string{tcp, "none"}, bad: true},
		{name: "empty override", overrides: []string{}, bad: true},
		{name: "empty entry", overrides: []string{tcp, ""}, bad: true},
		{name: "invalid config", config: []config.P2PRelay{{Addr: "invalid"}}, bad: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			peers, err := selectedRelayPeers(test.overrides, test.config)
			if (err != nil) != test.bad {
				t.Fatalf("unexpected error: %v", err)
			}
			if test.bad {
				return
			}
			if len(peers) > 1 {
				t.Fatalf("transports split into %d candidates", len(peers))
			}
			var got []string
			for _, p := range peers {
				for _, a := range p.Addrs {
					got = append(got, a.String()+"/p2p/"+p.ID.String())
				}
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

// Exercise the real mint/parse boundary without starting a host or doing DNS.
func TestMintSelectedOpenCarrier(t *testing.T) {
	for _, tc := range []struct {
		name      string
		overrides []string
		allow     bool
		want      string
	}{
		{"built-in", nil, true, "/dns4/relay.localai.io/tcp/4001/p2p/" + publicRelayID},
		{"creator off", nil, false, ""}, {"operator none", []string{"none"}, true, ""},
		{"operator transport", []string{"/ip4/127.0.0.1/tcp/1/p2p/" + publicRelayID}, true, "/ip4/127.0.0.1/tcp/1/p2p/" + publicRelayID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peers, err := selectedRelayPeers(tc.overrides, nil)
			if err != nil {
				t.Fatal(err)
			}
			store, err := p2ppair.NewJSONStore("", "test")
			if err != nil {
				t.Fatal(err)
			}
			svc, err := p2ppair.NewService(store, p2ppair.Config{ServerPeer: testIdentity(t), Relays: &p2pRuntime{openCarriers: peers}})
			if err != nil {
				t.Fatal(err)
			}
			m, err := svc.Mint(context.Background(), p2ppair.MintRequest{Kind: p2ppair.KindDevice, AllowOpenRelay: tc.allow})
			if err != nil {
				t.Fatal(err)
			}
			l, err := p2ppair.ParseLink(m.Link.String())
			if err != nil {
				t.Fatal(err)
			}
			var addrs []string
			var open []int
			if tc.want != "" {
				addrs = []string{tc.want}
				open = []int{0}
			}
			if !slices.Equal(l.RelayAddrStrings(), addrs) || !slices.Equal(l.Open, open) || len(l.Hints) != 0 {
				t.Fatalf("carriers=%v open=%v hints=%v", l.Relays, l.Open, l.Hints)
			}
		})
	}
}

func testIdentity(t *testing.T) p2pnet.ID {
	t.Helper()
	key := t.TempDir() + "/key"
	_, err := p2pnet.LoadOrCreateIdentity(key)
	if err != nil {
		t.Fatal(err)
	}
	id, err := p2pnet.IdentityPeerID(key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
