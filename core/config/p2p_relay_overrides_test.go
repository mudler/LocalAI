package config

import "testing"

func TestInvalidP2PRelayOverrides(t *testing.T) {
	const peer = "/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"
	for name, entries := range map[string][]string{
		"empty list":      {},
		"blank":           {" "},
		"missing peer ID": {"/ip4/127.0.0.1/tcp/4001"},
		"invalid peer ID": {"/ip4/127.0.0.1/tcp/4001/p2p/invalid"},
		"peer only":       {peer},
		"no transport":    {"/ip4/127.0.0.1" + peer},
		"bare UDP":        {"/ip4/127.0.0.1/udp/4001" + peer},
		"unspecified IP":  {"/ip6/::/tcp/4001" + peer},
		"zero port":       {"/dns4/relay.invalid/tcp/0" + peer},
		"mixed none":      {"/ip4/127.0.0.1/tcp/4001" + peer, "none"},
		"repeated none":   {"none", "none"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := ParseP2PRelayOverrides(entries); err == nil || got != nil {
				t.Fatalf("got %q, %v; want nil and an error", got, err)
			}
		})
	}
}
