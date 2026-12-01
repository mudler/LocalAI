// SPDX-License-Identifier: MIT
//go:build linux || darwin || windows

package application

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/tlsconf"
	"github.com/mudler/LocalAI/core/startup/firstinstall"
)

func TestOwnerFirstInstallRetry(t *testing.T) {
	for _, settingsOnRetry := range []bool{false, true} {
		root := t.TempDir()
		data, dir := filepath.Join(root, "data"), filepath.Join(root, "configuration")
		if !firstinstall.Prepare(data, dir) {
			t.Fatal("no initial claim")
		}
		if _, err := tlsconf.Resolve(filepath.Join(root, "missing.crt"), filepath.Join(root, "missing.key"), false, data); err == nil {
			t.Fatal("expected TLS startup failure")
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if settingsOnRetry {
			if err := os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cfg := &config.ApplicationConfig{DataPath: data, DynamicConfigsDir: dir, Addons: config.AddonConfig{Root: filepath.Join(data, "addons"), FirstInstall: firstinstall.Prepare(data, dir)}}
		a := &Application{applicationConfig: cfg}
		// Fail owner Open once too. Only a successful Open may consume the claim.
		if err := os.WriteFile(cfg.Addons.Root, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.openAddonHostSettings(); err == nil {
			t.Fatal("expected owner storage failure")
		}
		if err := os.Remove(cfg.Addons.Root); err != nil {
			t.Fatal(err)
		}
		cfg.Addons.FirstInstall = firstinstall.Prepare(data, dir)
		if !cfg.Addons.FirstInstall {
			t.Fatal("lost claim after owner bootstrap failure")
		}
		for i := 0; i < 2; i++ {
			if err := a.openAddonHostSettings(); err != nil {
				t.Fatal(err)
			}
			s, err := a.addonHostSettings.Snapshot(t.Context())
			a.addonHostSettingsClose()
			if err != nil {
				t.Fatal(err)
			}
			want, source := "all", "first-install-defaults"
			if settingsOnRetry {
				want, source = "", "effective-host-config"
			}
			if s.Policy.Default != want || s.Policy.Ceiling != want || s.Migration.Source != source {
				t.Fatalf("restart %d: unexpected bootstrap snapshot %+v", i, s)
			}
			cfg.Addons.FirstInstall = firstinstall.Prepare(data, dir)
			if cfg.Addons.FirstInstall {
				t.Fatal("owner commit left pending claim")
			}
		}
	}
}
