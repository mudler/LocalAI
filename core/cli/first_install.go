// SPDX-License-Identifier: MIT
package cli

import (
	"os"
	"path/filepath"
)

// claimFirstInstall returns true only to the process which created the final
// directory. Even an empty existing config directory may belong to a legacy
// installation which never explicitly saved its implicit Off policy.
func claimFirstInstall(dataDir, configDir string) bool {
	if !filepath.IsAbs(dataDir) || !filepath.IsAbs(configDir) {
		return false
	}
	if _, err := os.Lstat(configDir); !os.IsNotExist(err) {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(dataDir), 0750); err != nil {
		return false
	}
	return os.Mkdir(dataDir, 0750) == nil
}
