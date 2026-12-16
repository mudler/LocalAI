// SPDX-License-Identifier: MIT
package localai

import (
	"context"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
)

// AddonRecommendations answers models.recommend from the service of
// GET /api/models/recommended.
func AddonRecommendations(svc *RecommendedModelsService) func(context.Context) (hostops.ModelRecommendations, error) {
	return func(ctx context.Context) (hostops.ModelRecommendations, error) {
		resp, err := svc.Recommend(ctx)
		if err != nil {
			return hostops.ModelRecommendations{}, err
		}
		out := hostops.ModelRecommendations{Tier: resp.Tier, NothingFits: resp.NothingFits, Models: []hostops.ModelRecommendation{}}
		for _, m := range resp.Models {
			out.Models = append(out.Models, hostops.ModelRecommendation{
				ID: m.ID, Name: m.Name, Role: m.Role, Reason: m.Reason, License: m.License, ContextSize: m.ContextSize,
				MemoryBytes: m.MemoryBytes, SizeBytes: m.SizeBytes, Fit: m.Fit, Installed: m.Installed,
			})
		}
		return out, nil
	}
}
