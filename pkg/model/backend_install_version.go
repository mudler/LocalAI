package model

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/xlog"
)

// BackendMetadataLocalAIVersionKey is the metadata.json key in which the
// gallery records the LocalAI version that installed a backend. The gallery
// writes it and the loader reads it, so both refer to this one name.
const BackendMetadataLocalAIVersionKey = "localai_version"

// runningLocalAIVersion returns the version of this LocalAI build. It is a
// variable so tests can stand in for a released build.
var runningLocalAIVersion = func() string { return internal.Version }

// InstalledLocalAIVersion returns the LocalAI version recorded in the
// metadata.json of the backend directory, or "" when there is none (a backend
// installed before the version was recorded, or one copied in by hand).
func InstalledLocalAIVersion(backendDir string) string {
	// #nosec G304 -- backendDir is the directory of a backend run file that the loader resolved.
	data, err := os.ReadFile(filepath.Join(backendDir, "metadata.json"))
	if err != nil {
		return ""
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		return ""
	}
	v, _ := meta[BackendMetadataLocalAIVersionKey].(string)
	return v
}

// withInstalledVersionHint adds a hint to a failed backend load when the
// backend was installed by another LocalAI version. A backend keeps its
// environment on the backends volume across image upgrades, and an environment
// built for an older image can fail to load with an error that names neither
// the backend nor the upgrade (mudler/LocalAI#10720). The hint only adds
// context: it does not change whether the load fails.
//
// uri is the backend run file. Nothing is added when uri is not a file, when
// either version is unknown (source builds have no version), or when the
// versions are equal.
func withInstalledVersionHint(backend, uri string, err error) error {
	if err == nil || uri == "" {
		return err
	}
	if fi, statErr := os.Stat(uri); statErr != nil || fi.IsDir() {
		return err
	}
	running := runningLocalAIVersion()
	if running == "" {
		return err
	}
	dir := filepath.Dir(uri)
	installed := InstalledLocalAIVersion(dir)
	if installed == "" || installed == running {
		return err
	}
	name := filepath.Base(dir)
	xlog.Warn("Backend failed to load and was installed by another LocalAI version; upgrade or reinstall it",
		"backend", backend, "installed_by", installed, "running", running)
	return fmt.Errorf("%w (backend %q was installed by LocalAI %s and this is LocalAI %s: if it loaded before the upgrade, upgrade or reinstall it with 'local-ai backends install %s')",
		err, name, installed, running, name)
}
