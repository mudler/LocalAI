package application

import (
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/voiceprofile"
)

// stagedInputRoots lists the directories where the server keeps files that a
// request can hand to a backend: decoded request media and earlier results,
// models, and the clips of saved voice profiles. The data directory as a whole
// is not in the list, because it also holds databases and keys. Uploads that
// live only for one request are in the temporary directory, which the staging
// client always allows.
func stagedInputRoots(cfg *config.ApplicationConfig) []string {
	roots := []string{cfg.GeneratedContentDir}
	if cfg.SystemState != nil {
		roots = append(roots, cfg.SystemState.Model.ModelsPath)
	}
	if cfg.DataPath != "" {
		roots = append(roots, filepath.Join(cfg.DataPath, voiceprofile.DirectoryName))
	}
	return roots
}
