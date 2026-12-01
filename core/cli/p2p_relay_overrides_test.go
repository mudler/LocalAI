package cli

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/mudler/LocalAI/core/config"
)

func TestP2PRelayOverrides(t *testing.T) {
	const env = "LOCALAI_P2P_RELAYS"
	const peer = "/p2p/12D3KooWAxp4cWo1adPxAptWJtXWHY4XvGfHA6VUwRirfwFdzWSp"
	const tcp = "/dns4/relay.invalid/tcp/4001" + peer
	const quic = "/dns4/relay.invalid/udp/4001/quic-v1" + peer
	for _, tc := range []struct {
		name, env   string
		flags, want []string
		unset       bool
		errSource   string
	}{
		{name: "unset", unset: true},
		{name: "environment list", env: quic + ", " + tcp, want: []string{quic, tcp}},
		{name: "repeatable flags replace malformed environment", env: "invalid", flags: []string{tcp, quic}, want: []string{tcp, quic}},
		{name: "flag direct only", env: tcp, flags: []string{"none"}, want: []string{"none"}},
		{name: "environment direct only", env: "none", want: []string{"none"}},
		{name: "empty environment", errSource: env},
		{name: "leading comma", env: "," + tcp, errSource: env},
		{name: "middle empty", env: tcp + ",," + quic, errSource: env},
		{name: "trailing comma", env: tcp + ",", errSource: env},
		{name: "environment mixed none", env: "none," + tcp, errSource: env},
		{name: "invalid flag does not fall back", env: tcp, flags: []string{""}, errSource: "--p2p-relay"},
		{name: "mixed flags", flags: []string{tcp, "none"}, errSource: "--p2p-relay"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(env, tc.env)
			if tc.unset {
				if err := os.Unsetenv(env); err != nil {
					t.Fatal(err)
				}
			}
			var cmd struct {
				Run RunCMD `cmd:""`
			}
			dir := t.TempDir()
			parser, err := kong.New(&cmd, kong.Vars{"backendssystempath": dir, "basepath": dir, "galleries": "[]", "backends": "[]", "generatedcontentpath": dir, "uploadpath": dir, "version": "test"})
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"run"}
			for _, v := range tc.flags {
				args = append(args, "--p2p-relay", v)
			}
			if _, err := parser.Parse(args); err != nil {
				t.Fatal(err)
			}
			addrs, err := cmd.Run.resolveP2PRelayOverrides()
			if tc.errSource != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errSource) {
					t.Fatalf("want %s error, got %v", tc.errSource, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var app config.ApplicationConfig
			config.WithP2PRelayOverrides(addrs)(&app)
			if !reflect.DeepEqual(app.P2PRelayOverrides, tc.want) {
				t.Fatalf("got %#v, want %#v", app.P2PRelayOverrides, tc.want)
			}
		})
	}
}
