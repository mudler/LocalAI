// SPDX-License-Identifier: MIT
package lint_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/lint"
)

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 16)...)

func hello() map[string]any {
	return map[string]any{
		"schemaVersion": 1, "id": "hello", "version": "0.1.0", "executable": "hello",
		"os": "linux", "arch": "amd64",
		"host": map[string]any{"min": 1, "max": 1}, "api": map[string]any{"min": 2, "max": 2},
		"protocol": map[string]any{"min": 1, "max": 1}, "dataFormat": map[string]any{"min": 1, "max": 1},
		"capabilities": map[string]any{
			"tools":            []string{"greet"},
			"skillDefinitions": []map[string]any{{"name": "hello"}},
			"toolDefinitions": []map[string]any{{
				"name": "greet", "description": "Greet a person by name.", "kind": "read",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string", "maxLength": 80}}, "required": []string{"name"}, "additionalProperties": false},
			}},
		},
	}
}

// pkg writes a package tree: the manifest, a runnable executable and the
// extra files given.
func pkg(t *testing.T, m map[string]any, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	if m != nil {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		files["manifest.json"] = b
	}
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func good(t *testing.T) string {
	d := pkg(t, hello(), map[string][]byte{"hello": []byte("#!/bin/sh\n")})
	if err := os.Chmod(filepath.Join(d, "hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func host() *contract.HostCompatibility {
	return &contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion, DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"}
}

func codes(r lint.Report, sev lint.Severity) map[string]bool {
	out := map[string]bool{}
	for _, f := range r.Findings {
		if f.Severity == sev {
			out[f.Code] = true
		}
	}
	return out
}

func skip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not readable on Windows")
	}
}

func TestCleanPackage(t *testing.T) {
	skip(t)
	r := lint.Dir(good(t), lint.Options{Host: host()})
	if !r.OK() || len(r.Findings) != 0 {
		t.Fatalf("want a clean report, got %+v", r.Findings)
	}
	if r.ID != "hello" || r.Version != "0.1.0" {
		t.Fatalf("identity not reported: %+v", r)
	}
}

func TestMissingManifest(t *testing.T) {
	r := lint.Dir(t.TempDir(), lint.Options{Host: host()})
	if !codes(r, lint.Error)[lint.CodeManifestMissing] || r.OK() {
		t.Fatalf("got %+v", r.Findings)
	}
}

func TestMissingDirectory(t *testing.T) {
	r := lint.Dir(filepath.Join(t.TempDir(), "nope"), lint.Options{Host: host()})
	if !codes(r, lint.Error)[lint.CodeManifestMissing] {
		t.Fatalf("got %+v", r.Findings)
	}
}

func TestManifestRules(t *testing.T) {
	skip(t)
	cases := map[string]func(m map[string]any){
		"unknown field":      func(m map[string]any) { m["surprise"] = 1 },
		"reserved id":        func(m map[string]any) { m["id"] = "api" },
		"bad version":        func(m map[string]any) { m["version"] = "latest" },
		"absolute exec path": func(m map[string]any) { m["executable"] = "/bin/sh" },
		"action tool without actions": func(m map[string]any) {
			m["capabilities"].(map[string]any)["toolDefinitions"].([]map[string]any)[0]["kind"] = "action"
		},
		"wrong api": func(m map[string]any) { m["api"] = map[string]any{"min": 1, "max": 1} },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			m := hello()
			mut(m)
			d := pkg(t, m, map[string][]byte{"hello": []byte("x")})
			_ = os.Chmod(filepath.Join(d, "hello"), 0o755)
			r := lint.Dir(d, lint.Options{Host: host()})
			if r.OK() || !codes(r, lint.Error)[lint.CodeManifestInvalid] {
				t.Fatalf("want manifest_invalid, got %+v", r.Findings)
			}
			if codes(r, lint.Error)[lint.CodeHostIncompatible] {
				t.Fatalf("a manifest refused by ParseManifest must not be reported twice: %+v", r.Findings)
			}
		})
	}
}

func TestInvalidJSON(t *testing.T) {
	d := pkg(t, nil, map[string][]byte{"manifest.json": []byte("{not json"), "hello": []byte("x")})
	r := lint.Dir(d, lint.Options{Host: host()})
	if !codes(r, lint.Error)[lint.CodeManifestInvalid] {
		t.Fatalf("got %+v", r.Findings)
	}
}

func TestFeatureLevelAboveHost(t *testing.T) {
	skip(t)
	m := hello()
	m["featureLevel"] = contract.HostFeatureLevel + 1
	d := pkg(t, m, map[string][]byte{"hello": []byte("x")})
	_ = os.Chmod(filepath.Join(d, "hello"), 0o755)
	r := lint.Dir(d, lint.Options{Host: host()})
	if !codes(r, lint.Error)[lint.CodeHostIncompatible] {
		t.Fatalf("want host_incompatible, got %+v", r.Findings)
	}
}

func TestExecutable(t *testing.T) {
	skip(t)
	t.Run("missing", func(t *testing.T) {
		r := lint.Dir(pkg(t, hello(), map[string][]byte{}), lint.Options{Host: host()})
		if !codes(r, lint.Error)[lint.CodeExecutableMissing] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("not executable", func(t *testing.T) {
		r := lint.Dir(pkg(t, hello(), map[string][]byte{"hello": []byte("x")}), lint.Options{Host: host()})
		if !codes(r, lint.Error)[lint.CodeExecutableMode] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("symlink is not a file", func(t *testing.T) {
		d := pkg(t, hello(), map[string][]byte{"real": []byte("x")})
		_ = os.Chmod(filepath.Join(d, "real"), 0o755)
		if err := os.Symlink("real", filepath.Join(d, "hello")); err != nil {
			t.Skip(err)
		}
		r := lint.Dir(d, lint.Options{Host: host()})
		if !codes(r, lint.Error)[lint.CodeExecutableMissing] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("windows needs .exe", func(t *testing.T) {
		d := pkg(t, hello(), map[string][]byte{"hello": []byte("x")})
		r := lint.Dir(d, lint.Options{Host: host(), GOOS: "windows"})
		if !codes(r, lint.Error)[lint.CodeExecutableMode] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("the package's execute bit wins over the file mode", func(t *testing.T) {
		// What a zip unpacked on Windows looks like: no bit on disk.
		d := pkg(t, hello(), map[string][]byte{"hello": []byte("x")})
		r := lint.Dir(d, lint.Options{Host: host(), ExecBit: func(string) bool { return true }})
		if codes(r, lint.Error)[lint.CodeExecutableMode] {
			t.Fatalf("got %+v", r.Findings)
		}
		r = lint.Dir(good(t), lint.Options{Host: host(), ExecBit: func(string) bool { return false }})
		if !codes(r, lint.Error)[lint.CodeExecutableMode] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("source tree skips the executable", func(t *testing.T) {
		r := lint.Dir(pkg(t, hello(), map[string][]byte{}), lint.Options{Host: host(), Source: true})
		if !r.OK() {
			t.Fatalf("got %+v", r.Findings)
		}
	})
}

func withUI(m map[string]any, ui map[string]any) map[string]any {
	c := m["capabilities"].(map[string]any)
	c["ui"] = ui
	return m
}

func TestUIAssetsAndImages(t *testing.T) {
	skip(t)
	ui := func() map[string]any {
		return map[string]any{"sdk": map[string]any{"min": 1, "max": 2}, "entry": "ui/index.js", "css": []string{"ui/a.css"}, "icon": "ui/icon.png", "pages": []string{"main"}, "navigation": []string{"main"}, "mainPage": "main"}
	}
	build := func(t *testing.T, files map[string][]byte) lint.Report {
		files["hello"] = []byte("x")
		d := pkg(t, withUI(hello(), ui()), files)
		_ = os.Chmod(filepath.Join(d, "hello"), 0o755)
		return lint.Dir(d, lint.Options{Host: host()})
	}
	all := func() map[string][]byte {
		return map[string][]byte{"ui/index.js": []byte("//"), "ui/a.css": []byte("a{}"), "ui/icon.png": png}
	}
	if r := build(t, all()); !r.OK() {
		t.Fatalf("a complete UI must be clean: %+v", r.Findings)
	}
	t.Run("missing entry", func(t *testing.T) {
		f := all()
		delete(f, "ui/index.js")
		if r := build(t, f); !codes(r, lint.Error)[lint.CodeAssetMissing] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("missing css", func(t *testing.T) {
		f := all()
		delete(f, "ui/a.css")
		if r := build(t, f); !codes(r, lint.Error)[lint.CodeAssetMissing] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("icon bytes are not a png", func(t *testing.T) {
		f := all()
		f["ui/icon.png"] = []byte("not an image")
		if r := build(t, f); !codes(r, lint.Error)[lint.CodeImageInvalid] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("icon missing", func(t *testing.T) {
		f := all()
		delete(f, "ui/icon.png")
		if r := build(t, f); !codes(r, lint.Error)[lint.CodeImageInvalid] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
	t.Run("icon empty", func(t *testing.T) {
		f := all()
		f["ui/icon.png"] = nil
		if r := build(t, f); !codes(r, lint.Error)[lint.CodeImageInvalid] {
			t.Fatalf("got %+v", r.Findings)
		}
	})
}

func TestSkillsVerifier(t *testing.T) {
	skip(t)
	boom := errors.New("skill hello: SKILL.md is missing")
	var gotNil bool
	opt := lint.Options{Host: host(), Skills: func(f fs.FS, _ contract.Manifest) error {
		gotNil = f == nil
		return boom
	}}
	r := lint.Dir(good(t), opt)
	if !codes(r, lint.Error)[lint.CodeSkillsInvalid] || !gotNil {
		t.Fatalf("got %+v (nil skills fs: %v)", r.Findings, gotNil)
	}
	d := good(t)
	if err := os.MkdirAll(filepath.Join(d, "skills", "hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The folder is only readable during the run, so the check is made there.
	r = lint.Dir(d, lint.Options{Host: host(), Skills: func(f fs.FS, _ contract.Manifest) error {
		if f == nil {
			return errors.New("no skills folder")
		}
		if _, err := fs.Stat(f, "hello"); err != nil {
			return errors.New("the verifier must see the folder that holds one folder per skill")
		}
		return nil
	}})
	if !r.OK() {
		t.Fatalf("got %+v", r.Findings)
	}
}

func TestSkillsFolderThatIsAFile(t *testing.T) {
	skip(t)
	d := good(t)
	if err := os.WriteFile(filepath.Join(d, "skills"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := lint.Dir(d, lint.Options{Host: host(), Skills: func(fs.FS, contract.Manifest) error { return nil }})
	if !codes(r, lint.Error)[lint.CodeSkillsInvalid] {
		t.Fatalf("got %+v", r.Findings)
	}
}

func TestNoSkillWarning(t *testing.T) {
	skip(t)
	m := hello()
	delete(m["capabilities"].(map[string]any), "skillDefinitions")
	d := pkg(t, m, map[string][]byte{"hello": []byte("x")})
	_ = os.Chmod(filepath.Join(d, "hello"), 0o755)
	r := lint.Dir(d, lint.Options{Host: host()})
	if !r.OK() || !codes(r, lint.Warning)[lint.CodeNoSkill] {
		t.Fatalf("a missing skill is a warning, not an error: %+v", r.Findings)
	}
}

func TestOtherPlatformWarning(t *testing.T) {
	skip(t)
	m := hello()
	m["os"], m["arch"] = "plan9", "mips"
	d := pkg(t, m, map[string][]byte{"hello": []byte("x")})
	_ = os.Chmod(filepath.Join(d, "hello"), 0o755)
	r := lint.Dir(d, lint.Options{})
	if !codes(r, lint.Warning)[lint.CodeOtherPlatform] {
		t.Fatalf("got %+v", r.Findings)
	}
}

func TestEveryFindingIsReported(t *testing.T) {
	skip(t)
	m := withUI(hello(), map[string]any{"sdk": map[string]any{"min": 1, "max": 2}, "entry": "ui/index.js", "icon": "ui/icon.png", "pages": []string{"main"}})
	d := pkg(t, m, map[string][]byte{})
	r := lint.Dir(d, lint.Options{Host: host()})
	c := codes(r, lint.Error)
	for _, want := range []string{lint.CodeExecutableMissing, lint.CodeAssetMissing, lint.CodeImageInvalid} {
		if !c[want] {
			t.Errorf("missing finding %s in %+v", want, r.Findings)
		}
	}
	if r.Errors() < 3 {
		t.Errorf("errors = %d", r.Errors())
	}
}

func TestReportJSONShape(t *testing.T) {
	skip(t)
	r := lint.Dir(pkg(t, hello(), map[string][]byte{}), lint.Options{Host: host()})
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Findings []struct{ Severity, Code, Path, Message string }
	}
	if err := json.Unmarshal(b, &back); err != nil || len(back.Findings) == 0 || back.Findings[0].Code == "" {
		t.Fatalf("%s %v", b, err)
	}
}

// The example add-on of the repository is the reference of a good package, so
// its source tree must stay clean.
func TestExampleSourceTreeIsClean(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "examples", "addon-hello")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("example not found")
	}
	r := lint.Dir(dir, lint.Options{Source: true})
	if !r.OK() {
		t.Fatalf("%+v", r.Findings)
	}
}

func TestZipErrorFinding(t *testing.T) {
	var r lint.Report
	r.AddZipError("digest_mismatch", "A file of the zip does not match its digest")
	if r.OK() || r.Findings[0].Code != "zip_invalid:digest_mismatch" || r.Findings[0].Severity != lint.Error {
		t.Fatalf("got %+v", r.Findings)
	}
	r = lint.Report{}
	r.AddZipError("", "bad")
	if r.Findings[0].Code != lint.CodeZipInvalid {
		t.Fatalf("got %+v", r.Findings)
	}
}
