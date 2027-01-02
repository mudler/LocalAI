// SPDX-License-Identifier: MIT
package packages

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

const themeManifestJSON = `{
  "schemaVersion": 1, "id": "winter-cabin", "version": "1.0.0", "kind": "theme",
  "os": "any", "arch": "any", "featureLevel": 44,
  "host": {"min": 1, "max": 1}, "api": {"min": 2, "max": 2}, "protocol": {"min": 1, "max": 1}, "dataFormat": {"min": 1, "max": 1},
  "capabilities": {"theme": {"schema": 1, "title": "Winter cabin",
    "roles": {"dark": {"canvas": "#0d1520", "card": "#152131", "text": "#e6edf5", "muted": "#9fb0c3", "accent": "#7fb8ff", "on-accent": "#06111e", "inset": "#0a1119", "hover": "#1d2d42", "accent-text": "#a9cfff", "accent-wash": "#1a3050"}}}}
}`

func themeInstaller(t *testing.T, level uint64) *Installer {
	t.Helper()
	// StageFile refuses a root that other users can open, and t.TempDir is
	// 0755. Name a folder below it, which StageFile makes private.
	root := filepath.Join(t.TempDir(), "root")
	// Commit makes the package read-only. Open it again so that TempDir can
	// remove it; cleanups run last in, first out.
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o700) // #nosec G302 -- a test folder
			}
			return nil
		})
	})
	return &Installer{Root: root, Host: contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, FeatureLevel: level, OS: "linux", Arch: "amd64"}}
}

func themeZip(t *testing.T, manifest string, extra ...zipformat.Entry) string {
	t.Helper()
	var b bytes.Buffer
	files := append([]zipformat.Entry{{Name: "manifest.json", Data: []byte(manifest)}}, extra...)
	if err := zipformat.Write(&b, "winter-cabin", "1.0.0", "any", "any", "", files); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "winter-cabin.zip")
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A theme zip has no executable and fits every platform: it stages and
// commits like any file package, and the receipt says it is unsigned.
func TestStageThemeFile(t *testing.T) {
	inst := themeInstaller(t, contract.HostFeatureLevel)
	s, err := inst.StageFile(context.Background(), themeZip(t, themeManifestJSON), "winter-cabin.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	rc := s.Receipt()
	if rc.Origin != zipformat.OriginLabel || rc.Verification != zipformat.Verification || !rc.Manifest.IsTheme() || rc.Manifest.Executable != "" {
		t.Fatalf("receipt: %+v", rc)
	}
	out, err := inst.Commit(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out.Directory, "manifest.json")); err != nil {
		t.Fatal(err)
	}
}

func TestStageThemeFileRefusals(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
		level    uint64
		extra    []zipformat.Entry
	}{
		{"an older host", themeManifestJSON, contract.ThemeFeatureLevel - 1, nil},
		{"a failing text contrast", strings.Replace(themeManifestJSON, `"muted": "#9fb0c3"`, `"muted": "#152131"`, 1), contract.HostFeatureLevel, nil},
		{"a css breakout in a colour", strings.Replace(themeManifestJSON, `"#152131"`, `"#152131;}body{display:none"`, 1), contract.HostFeatureLevel, nil},
		{"an executable file", themeManifestJSON, contract.HostFeatureLevel, []zipformat.Entry{{Name: "run", Data: []byte("x"), Exec: true}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inst := themeInstaller(t, c.level)
			if _, err := inst.StageFile(context.Background(), themeZip(t, c.manifest, c.extra...), "x.zip", nil); err == nil {
				t.Fatal("staged a theme that must be refused")
			}
			if ents, _ := os.ReadDir(inst.Root); len(ents) != 0 {
				t.Fatalf("a refused file left a stage behind: %v", ents)
			}
		})
	}
}
