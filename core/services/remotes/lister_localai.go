package remotes

import (
	"context"
	"sort"

	"github.com/mudler/LocalAI/core/config"
)

type modelsList struct {
	Data []upstreamModelEntry `json:"data"`
}

type upstreamModelEntry struct {
	ID            string `json:"id"`
	ContextLength *int   `json:"context_length"`
	ContextSize   *int   `json:"context_size"`
	MaxModelLen   *int   `json:"max_model_len"`
}

func (m upstreamModelEntry) contextSize() int {
	return positiveContextSize(m.ContextLength, m.ContextSize, m.MaxModelLen)
}

type capabilitiesList struct {
	Data []capabilitiesEntry `json:"data"`
}

type capabilitiesEntry struct {
	ID            string   `json:"id"`
	Capabilities  []string `json:"capabilities"`
	ContextLength *int     `json:"context_length"`
	ContextSize   *int     `json:"context_size"`
}

func (m capabilitiesEntry) contextSize() int {
	return positiveContextSize(m.ContextLength, m.ContextSize)
}

// positiveContextSize returns the first advertised positive context size.
// Upstreams disagree on the field name; zero means none was usable.
func positiveContextSize(values ...*int) int {
	for _, v := range values {
		if v != nil && *v > 0 {
			return *v
		}
	}
	return 0
}

// listLocalAI reads the model ids from /v1/models and what each model can do
// from /v1/models/capabilities. A remote that does not answer the second call
// (an older version, or a key that may not use it) gets chat for every model.
func (f fetcher) listLocalAI(ctx context.Context, t target) ([]UpstreamModel, error) {
	var list modelsList
	if err := f.get(ctx, t.endpoint("/v1/models", nil), bearer(t.key), &list); err != nil {
		return nil, err
	}
	usecases := map[string][]string{}
	contextSizes := map[string]int{}
	var caps capabilitiesList
	if err := f.get(ctx, t.endpoint("/v1/models/capabilities", nil), bearer(t.key), &caps); err == nil {
		for _, m := range caps.Data {
			usecases[m.ID] = validUsecases(m.Capabilities)
			if size := m.contextSize(); size > 0 {
				contextSizes[m.ID] = size
			}
		}
	}
	seen := map[string]bool{}
	models := make([]UpstreamModel, 0, len(list.Data))
	for _, m := range list.Data {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		u, ok := usecases[m.ID]
		if !ok {
			u = []string{config.UsecaseChat}
		}
		size := contextSizes[m.ID]
		if size == 0 {
			size = m.contextSize()
		}
		models = append(models, UpstreamModel{ID: m.ID, Usecases: u, ContextSize: size})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}
