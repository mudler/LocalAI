package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// ReportBlockedForTest is reportBlocked.
func (s *Service) ReportBlockedForTest(ctx context.Context, rec session.ChatRecord) bool {
	return s.reportBlocked(ctx, rec)
}
