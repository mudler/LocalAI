// SPDX-License-Identifier: MIT

package replication

import (
	"bytes"
	"context"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ModelNames returns only configured model names from the published set.
// The replica never evaluates templates, opens a model backend, loads API
// keys or claims the corresponding weights are installed locally.
func (s *Store) ModelNames(ctx context.Context) (Receipt, []string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	current, err := s.Current(ctx)
	if err != nil {
		return Receipt{}, nil, err
	}
	id := current.Points["core.models"]
	if id == "" {
		return Receipt{}, nil, ErrMissing
	}
	p, err := s.find(ctx, "core.models", id)
	if err != nil {
		return Receipt{}, nil, err
	}
	if p.Format != "tree" || p.Version != 1 {
		return Receipt{}, nil, ErrUnsupported
	}
	m, err := s.load(p)
	if err != nil {
		return Receipt{}, nil, err
	}
	var names []string
	for _, f := range m.Files {
		if f.Kind != Model || path.Dir(f.Path) != "models" || strings.HasPrefix(path.Base(f.Path), ".") {
			continue
		}
		if f.Size > 16<<20 {
			return Receipt{}, nil, ErrInvalid
		}
		var doc bytes.Buffer
		if err := s.writeFile(ctx, f, &doc); err != nil {
			return Receipt{}, nil, err
		}
		var model struct {
			Name string `yaml:"name"`
		}
		if err := yaml.Unmarshal(doc.Bytes(), &model); err != nil {
			return Receipt{}, nil, ErrCorrupt
		}
		if model.Name != "" {
			names = append(names, model.Name)
		}
	}
	slices.Sort(names)
	return p, slices.Compact(names), nil
}
