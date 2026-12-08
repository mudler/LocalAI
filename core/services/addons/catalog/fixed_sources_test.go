// SPDX-License-Identifier: MIT
package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFixedSourceDeclarations(t *testing.T) {
	const policy = `{"issuer":"https://issuer.example","identityRegex":"^builder@v[0-9]+$","sourceRepository":"https://code.invalid/o/r"}`
	const entry = `{"id":"fixture","name":"Fixture","url":"oci://registry.example/release/library:1","kind":"addon","format":"library","policy":` + policy + `}`
	for _, tc := range []struct {
		name, raw string
		valid     bool
	}{
		{"addon", entry, true}, {"model", strings.NewReplacer(`"addon"`, `"model"`, `"format":"library"`, `"format":"gallery"`).Replace(entry), true},
		{"backend", strings.NewReplacer(`"addon"`, `"backend"`, `"format":"library"`, `"format":"gallery"`, `"policy":`, `"imagePolicy":`+policy+`,"policy":`).Replace(entry), true},
		{"pattern without caller", strings.Replace(entry, `,"sourceRepository":"https://code.invalid/o/r"`, "", 1), false},
		{"optional signature", strings.Replace(entry, `"issuer":`, `"requireSignature":false,"issuer":`, 1), false},
		{"same ID twice", entry + "," + entry, false}, {"same address twice", entry + "," + strings.Replace(entry, `"id":"fixture"`, `"id":"other"`, 1), false},
		{"no explicit reference", strings.Replace(entry, `library:1`, `library`, 1), false}, {"unexpected field", strings.Replace(entry, `"name":`, `"mirrors":[],"name":`, 1), false},
		{"duplicate policy field", strings.Replace(entry, `"issuer":`, `"issuer":"https://other.invalid","issuer":`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseFixedSources(json.RawMessage("[" + tc.raw + "]"))
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}

func TestFixedSourceStore(t *testing.T) {
	const body = `[{"id":"a","name":"A","kind":"addon","format":"library","url":"oci://registry.example/release/a:1","policy":{"issuer":"issuer","identity":"fixture"}},{"id":"b","name":"B","kind":"model","format":"gallery","url":"oci://registry.example/release/b:1","policy":{"issuer":"issuer","identity":"fixture"}}]`
	path := StorePath(t.TempDir())
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.CheckFixedSources([]byte(body)); err != nil || len(store.Entries()) != 0 {
		t.Fatal("preview mutated store", err)
	}
	if err = store.ApplyFixedSources([]byte(body)); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.ApplyFixedSources([]byte(body)); err != nil || len(store.Entries()) != 2 {
		t.Fatal("replay", err)
	}
	if err = store.SetEnabled("b", false); err != nil {
		t.Fatal(err)
	}
	changed := strings.ReplaceAll(body, `"a"`, `"c"`)
	changed = strings.ReplaceAll(changed, "/a:1", "/c:1")
	if err = store.ApplyFixedSources([]byte(changed)); err == nil || len(store.Entries()) != 2 {
		t.Fatal("disabled source must refuse whole set", err)
	}
}

func TestFixedSourceTombstone(t *testing.T) {
	store, err := OpenStore(StorePath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	store.sources["removed"] = Source{ID: "removed", Name: "Removed", Default: true, Removed: true, Kind: KindAddon, URL: "oci://registry.example/release/removed:1"}
	body := []byte(`[{"id":"removed","name":"Removed","kind":"addon","format":"library","url":"oci://registry.example/release/removed:1","policy":{"issuer":"issuer","identity":"fixture"}}]`)
	if store.CheckFixedSources(body) == nil || store.ApplyFixedSources(body) == nil || !store.Removed("removed") {
		t.Fatal("removed source was accepted")
	}
}
