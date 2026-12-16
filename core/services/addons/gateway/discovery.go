// SPDX-License-Identifier: MIT
package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Discovery reads the owner's catalog. Apps is actor-scoped; the other two
// are declarations for trusted host consumers, not permission to use an add-on.
// A successful empty catalog is distinct from an owner that could not answer.
type Discovery interface {
	Apps(context.Context, contract.Actor) (apps.List, error)
	ConnectorKinds(context.Context) ([]connectors.Kind, error)
	AutomationSources(context.Context) ([]addons.AutomationSource, error)
}

var _ Discovery = (*Gateway)(nil)

const automationSourcesPath = "/addons/automation-sources"

func (g *Gateway) AutomationSources(ctx context.Context) ([]addons.AutomationSource, error) {
	if g.Forward != nil {
		return g.Forward.automationSources(ctx)
	}
	return g.localAutomationSources(ctx)
}

func (g *Gateway) localAutomationSources(ctx context.Context) ([]addons.AutomationSource, error) {
	if g.Manager == nil || g.Forward != nil {
		return nil, ErrUnavailable
	}
	sources, err := g.Manager.AutomationSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return sources, nil
}

func (c *Carrier) automationSources(ctx context.Context) ([]addons.AutomationSource, error) {
	ctx, cancel := context.WithTimeout(ctx, c.readTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.config.OwnerAddress+automationSourcesPath, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	// Like the apps list this carries manifest metadata, never file contents.
	// Read one byte past the budget so a truncated JSON prefix cannot succeed.
	r := &io.LimitedReader{R: resp.Body, N: (2 << 20) + 1}
	var sources []addons.AutomationSource
	if resp.StatusCode != http.StatusOK || decode(r, &sources) != nil || r.N == 0 {
		return nil, ErrUnavailable
	}
	return sources, nil
}
