package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// SaveToolFilesForTest is saveToolFiles, for a spec of a request level that no
// turn with connector tools can have.
func (s *Service) SaveToolFilesForTest(ctx context.Context, a workspace.Actor, files []mcpconns.File) string {
	return s.saveToolFiles(ctx, a, files)
}
