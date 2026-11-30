// SPDX-License-Identifier: MIT
package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaimFirstInstall(t *testing.T) {
	root := t.TempDir()
	data, config := filepath.Join(root, "data"), filepath.Join(root, "configuration")
	if !claimFirstInstall(data, config) || claimFirstInstall(data, config) {
		t.Fatal("only the creator of a new data directory should claim first install")
	}
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if claimFirstInstall(filepath.Join(root, "replacement"), config) {
		t.Fatal("existing configuration could belong to an upgrade")
	}
	if claimFirstInstall("", config) || claimFirstInstall(data, "") {
		t.Fatal("missing paths cannot identify an install")
	}
}
