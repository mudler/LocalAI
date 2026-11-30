// SPDX-License-Identifier: MIT
package runtime

import (
	"context"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func (c Config) preparationHints(ctx context.Context, m contract.Manifest) []contract.PreparationHint {
	if c.Preparation == nil {
		return nil
	}
	var hints []contract.PreparationHint
	for _, d := range m.Capabilities.ToolDefinitions {
		if !contract.ValidPreparation(d) {
			continue
		}
		resource := *d.Preparation
		if h := c.Preparation(ctx, m, resource); resource.AllowsHint(h) {
			hints = append(hints, *h)
		}
	}
	return hints
}
