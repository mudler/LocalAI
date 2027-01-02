// SPDX-License-Identifier: MIT
package scripted_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/scripted"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

const helloManifest = `{
  "schemaVersion": 1, "id": "hello-js", "version": "0.1.0", "executable": "scriptrt", "os": "linux", "arch": "amd64",
  "host": {"min": 1, "max": 1}, "api": {"min": 2, "max": 2}, "protocol": {"min": 1, "max": 1}, "dataFormat": {"min": 1, "max": 1},
  "capabilities": {"tools": ["greet"], "toolDefinitions": [{"name": "greet", "description": "Greet a person by name.", "kind": "read",
    "inputSchema": {"type": "object", "properties": {"name": {"type": "string"}}, "required": ["name"], "additionalProperties": false}}]}
}`

func hello() scripted.Source {
	return scripted.Source{
		"addon.json":     `{"id":"hello-js","version":"0.1.0","title":"Hello","description":"Greets."}`,
		"script/main.js": "addon.tool({name:'greet'})",
		"tests/a.js":     "assert(true)",
	}
}

func with(src scripted.Source, k, v string) scripted.Source {
	out := scripted.Source{}
	for a, b := range src {
		out[a] = b
	}
	if v == "" {
		delete(out, k)
	} else {
		out[k] = v
	}
	return out
}

func manifestWith(t *testing.T, edit func(map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(helloManifest), &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func codes(fs []scripted.Finding) string {
	var c []string
	for _, f := range fs {
		c = append(c, f.Code)
	}
	return strings.Join(c, ",")
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		src  scripted.Source
		want string // substring of the error; empty: accepted
	}{
		{"hello is fine", hello(), ""},
		{"skill file", with(hello(), "skills/hello/SKILL.md", "# x"), ""},
		{"no files", scripted.Source{}, "no files"},
		{"no entry", with(hello(), "script/main.js", ""), "script/main.js is missing"},
		{"no meta", with(hello(), "addon.json", ""), "addon.json is missing"},
		{"html is refused", with(hello(), "index.html", "<p>"), "not a file of a script add-on"},
		{"wasm is refused", with(hello(), "script/x.wasm", "x"), "not a file of a script add-on"},
		{"escape", with(hello(), "script/../../x.js", "x"), "not a plain relative path"},
		{"absolute", with(hello(), "/script/x.js", "x"), "not a plain relative path"},
		{"nul byte", with(hello(), "script/x.js", "a\x00b"), "must be text"},
		{"too big", with(hello(), "script/big.js", strings.Repeat("a", scripted.MaxSourceBytes)), "together"},
		{"bad id", with(hello(), "addon.json", `{"id":"Hello","version":"1"}`), "id is 2-40"},
		{"no version", with(hello(), "addon.json", `{"id":"hello-js"}`), "version is required"},
		{"unknown field", with(hello(), "addon.json", `{"id":"hello-js","version":"1","network":["x"]}`), "unknown field"},
	}
	for _, c := range cases {
		err := scripted.Check(c.src)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	many := hello()
	for i := 0; i < scripted.MaxFiles; i++ {
		many["script/f"+string(rune('a'+i%26))+string(rune('a'+i/26))+".js"] = "x"
	}
	if err := scripted.Check(many); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("too many files: %v", err)
	}
}

func TestParseContent(t *testing.T) {
	good, _ := json.Marshal(map[string]any{"files": hello()})
	if _, err := scripted.ParseContent(string(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`not json`, `{"files":{}}`, `{"files":{"addon.json":"x"},"extra":1}`} {
		if _, err := scripted.ParseContent(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestLint(t *testing.T) {
	if fs := scripted.Lint([]byte(helloManifest)); len(fs) != 0 {
		t.Fatalf("hello: %v", fs)
	}
	if _, err := contract.ParseManifest([]byte(helloManifest)); err != nil {
		t.Fatalf("the fixture is not a valid manifest: %v", err)
	}
	cases := []struct {
		name string
		edit func(map[string]any)
		want string
	}{
		{"write tool", func(m map[string]any) {
			m["capabilities"].(map[string]any)["toolDefinitions"].([]any)[0].(map[string]any)["kind"] = "write"
		}, "tool_kind"},
		{"host operations", func(m map[string]any) {
			m["capabilities"].(map[string]any)["hostOperations"] = map[string]any{"operations": []string{"credentials.set"}}
		}, "capability_not_allowed"},
		{"credential hosts", func(m map[string]any) {
			m["capabilities"].(map[string]any)["credentialHosts"] = []string{"registry.example"}
		}, "capability_not_allowed"},
		{"other executable", func(m map[string]any) { m["executable"] = "run.sh" }, "executable"},
		{"top level field", func(m map[string]any) { m["launchMode"] = "always" }, "field_not_allowed"},
		{"no tools", func(m map[string]any) {
			c := m["capabilities"].(map[string]any)
			delete(c, "tools")
			delete(c, "toolDefinitions")
		}, "no_tools"},
		{"reserved id", func(m map[string]any) { m["id"] = contract.ReservedAddonIDs()[0] }, "id_reserved"},
	}
	for _, c := range cases {
		got := codes(scripted.Lint(manifestWith(t, c.edit)))
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if fs := scripted.Lint([]byte("{")); !scripted.Errors(fs) {
		t.Errorf("garbage passed: %v", fs)
	}
}

func readZip(t *testing.T, b []byte) map[string]*zip.File {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*zip.File{}
	for _, f := range zr.File {
		if n, ok := zipformat.CleanName(f); !ok {
			t.Fatalf("unsafe entry %q", f.Name)
		} else {
			out[n] = f
		}
	}
	return out
}

func body(t *testing.T, f *zip.File) []byte {
	t.Helper()
	r, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestAssembleRoundTrip reads the zip the way the installer does: the digest
// manifest lists every file with its digest, only the executable has the
// execute bit and the manifest parses with the platform of the target.
func TestAssembleRoundTrip(t *testing.T) {
	a, err := scripted.Assemble(hello(), []byte(helloManifest), []byte("\x7fELF-fake"), "darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if a.FileName != "hello-js-0.1.0-darwin-arm64.zip" || a.ID != "hello-js" {
		t.Fatalf("name %q id %q", a.FileName, a.ID)
	}
	files := readZip(t, a.Zip)
	zm, err := zipformat.ParseManifest(body(t, files[zipformat.ManifestName]))
	if err != nil {
		t.Fatal(err)
	}
	if zm.Executable != "scriptrt" || zm.OS != "darwin" || zm.Arch != "arm64" {
		t.Fatalf("digest manifest: %+v", zm)
	}
	listed := map[string]bool{}
	for _, f := range zm.Files {
		listed[f.Path] = true
		sum := sha256.Sum256(body(t, files[f.Path]))
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			t.Errorf("%s: digest differs", f.Path)
		}
		if exec := files[f.Path].Mode().Perm()&0o111 != 0; exec != (f.Path == zm.Executable) {
			t.Errorf("%s: execute bit is %v", f.Path, exec)
		}
	}
	for _, want := range []string{"manifest.json", "scriptrt", "addon.json", "script/main.js"} {
		if !listed[want] {
			t.Errorf("%s is not in the zip", want)
		}
	}
	if listed["tests/a.js"] {
		t.Error("tests were packed")
	}
	m, err := contract.ParseManifest(body(t, files["manifest.json"]))
	if err != nil {
		t.Fatal(err)
	}
	if m.OS != "darwin" || m.Arch != "arm64" || m.Executable != "scriptrt" {
		t.Fatalf("manifest platform: %s/%s %s", m.OS, m.Arch, m.Executable)
	}
	// Same input, same bytes: the digest the person sees is the one installed.
	b, _ := scripted.Assemble(hello(), []byte(helloManifest), []byte("\x7fELF-fake"), "darwin", "arm64")
	if !bytes.Equal(a.Zip, b.Zip) {
		t.Error("the zip is not reproducible")
	}
	w, err := scripted.Assemble(hello(), []byte(helloManifest), []byte("MZ"), "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readZip(t, w.Zip)["scriptrt.exe"]; !ok {
		t.Error("windows executable is not scriptrt.exe")
	}
}

func TestAssembleRefuses(t *testing.T) {
	bin := []byte("x")
	if _, err := scripted.Assemble(hello(), []byte(helloManifest), nil, "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "no scriptrt binary") {
		t.Errorf("no binary: %v", err)
	}
	bad := manifestWith(t, func(m map[string]any) { m["launchMode"] = "always" })
	if _, err := scripted.Assemble(hello(), bad, bin, "linux", "amd64"); err == nil {
		t.Error("a manifest that fails the policy was assembled")
	}
	other := with(hello(), "addon.json", `{"id":"other-js","version":"0.1.0"}`)
	if _, err := scripted.Assemble(other, []byte(helloManifest), bin, "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "not the one of this source") {
		t.Errorf("another source: %v", err)
	}
	if _, err := scripted.Assemble(hello(), []byte(helloManifest), bin, "", ""); err == nil {
		t.Error("no platform")
	}
}

// stub writes a scriptrt that answers --check and --describe like the real one.
func stub(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub is a shell script")
	}
	p := filepath.Join(t.TempDir(), "scriptrt")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil { // #nosec G306 -- a test stub
		t.Fatal(err)
	}
	return p
}

func TestDerive(t *testing.T) {
	ctx := context.Background()
	ok := stub(t, "case \"$1\" in --check) echo 'ok: 1 test';; --describe) cat <<'EOF'\n"+helloManifest+"\nEOF\n;; esac\n")
	d, err := scripted.Host{Binary: ok}.Derive(ctx, hello())
	if err != nil || scripted.Errors(d.Findings) || d.Meta.ID != "hello-js" || !strings.Contains(d.Check, "ok") {
		t.Fatalf("hello: %v %+v", err, d)
	}
	if _, err := contract.ParseManifest(d.Manifest); err != nil {
		t.Fatal(err)
	}

	failing := stub(t, "echo 'script/main.js: Line 3:1 Unexpected token' >&2; exit 1\n")
	d, err = scripted.Host{Binary: failing}.Derive(ctx, hello())
	if err != nil || codes(d.Findings) != "check_failed" || !strings.Contains(d.Findings[0].Message, "Unexpected token") {
		t.Fatalf("failing script: %v %+v", err, d.Findings)
	}

	// A script that asks for more than the policy allows is a finding even
	// though scriptrt accepted it.
	greedy := stub(t, "case \"$1\" in --check) echo ok;; --describe) echo '"+strings.ReplaceAll(string(manifestWith(t, func(m map[string]any) { m["launchMode"] = "always" })), "'", "")+"';; esac\n")
	d, err = scripted.Host{Binary: greedy}.Derive(ctx, hello())
	if err != nil || !strings.Contains(codes(d.Findings), "field_not_allowed") {
		t.Fatalf("greedy: %v %+v", err, d.Findings)
	}

	slow := stub(t, "sleep 5\n")
	d, err = scripted.Host{Binary: slow, Timeout: 100 * time.Millisecond}.Derive(ctx, hello())
	if err != nil || codes(d.Findings) != "check_failed" || !strings.Contains(d.Findings[0].Message, "stopped") {
		t.Fatalf("slow: %v %+v", err, d.Findings)
	}

	// A bad source never reaches the binary.
	d, err = scripted.Host{Binary: "/nonexistent"}.Derive(ctx, with(hello(), "index.html", "x"))
	if err != nil || codes(d.Findings) != "source_invalid" {
		t.Fatalf("bad source: %v %+v", err, d.Findings)
	}
	if _, err = (scripted.Host{}).Derive(ctx, hello()); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("no binary: %v", err)
	}
}

// TestDeriveEnvironment: the child sees a cleared environment.
func TestDeriveEnvironment(t *testing.T) {
	t.Setenv("LOCALAI_SECRET_FOR_TEST", "s3cret")
	probe := stub(t, "case \"$1\" in --check) if [ -n \"$LOCALAI_SECRET_FOR_TEST\" ]; then echo leaked >&2; exit 1; fi; echo ok;; --describe) cat <<'EOF'\n"+helloManifest+"\nEOF\n;; esac\n")
	d, err := scripted.Host{Binary: probe}.Derive(context.Background(), hello())
	if err != nil || scripted.Errors(d.Findings) {
		t.Fatalf("the child saw the environment: %v %+v", err, d.Findings)
	}
}
