package application

import (
	"slices"
	"testing"

	"github.com/mudler/LocalAI/core/config"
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
