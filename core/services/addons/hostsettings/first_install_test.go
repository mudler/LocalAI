// SPDX-License-Identifier: MIT
package hostsettings

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFirstInstallBootstrap(t *testing.T) {
	for _, tc := range []struct {
		name         string
		first        bool
		policy, want Policy
	}{
		{"implicit legacy off", false, Policy{}, Policy{}},
		{"fresh", true, Policy{AutoUpgradeAddons: true}, Policy{AutoUpgradeAddons: true, Ceiling: "all", Default: "all"}},
		{"explicit off", true, Policy{Default: "off"}, Policy{Default: "off"}},
		{"restricted", true, Policy{Ceiling: "registries"}, Policy{Ceiling: "registries"}},
		{"configured hosts", true, Policy{AllowedHosts: "example.org"}, Policy{AllowedHosts: "example.org"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "host-settings.json")
			store, err := Open(path, StandaloneBootstrap(tc.policy, tc.first))
			if err != nil {
				t.Fatal(err)
			}
			snap, err := store.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(snap.Policy, tc.want) {
				t.Fatalf("policy = %+v, want %+v", snap.Policy, tc.want)
			}
			if tc.name == "fresh" {
				off := "off"
				snap, err = store.Update(t.Context(), Patch{Ceiling: &off, Default: &off}, snap.Revision, "restrict")
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			// Even a repeated signal cannot change a persisted administrator choice.
			store, err = Open(path, StandaloneBootstrap(Policy{}, true))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			again, err := store.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			// Compare the persisted form: empty provider maps are canonicalized on disk.
			before, err := json.Marshal(snap)
			if err != nil {
				t.Fatal(err)
			}
			after, err := json.Marshal(again)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatalf("restart snapshot = %s; want %s", after, before)
			}
		})
	}
}
