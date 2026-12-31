// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// RecoverySet publishes membership separately from individual points. During
// a policy or schema change a partially copied group must not replace the
// last usable set. This is not a cross-database transaction.
type RecoverySet struct {
	Protocol int               `json:"protocol"`
	Points   map[string]string `json:"points"`
	External []string          `json:"external,omitempty"`
}

type catalog struct {
	Set    RecoverySet `json:"set"`
	SHA256 string      `json:"sha256"`
}

func (set RecoverySet) checksum() (string, error) {
	if set.Protocol != Protocol {
		return "", ErrUnsupported
	}
	if set.Points == nil || len(set.Points)+len(set.External) > 16384 {
		return "", ErrInvalid
	}
	for dataset, id := range set.Points {
		if !safeID(dataset) || !validHash.MatchString(id) {
			return "", ErrInvalid
		}
	}
	for i, dataset := range set.External {
		if !safeID(dataset) || set.Points[dataset] != "" || (i > 0 && dataset <= set.External[i-1]) {
			return "", ErrInvalid
		}
	}
	raw, err := json.Marshal(set)
	return digest(raw), err
}

// Current reads an atomically replaced file. It never guesses membership
// from whichever individual transfer happened to finish most recently.
func (s *Store) Current(ctx context.Context) (RecoverySet, error) {
	var c catalog
	if err := ctx.Err(); err != nil {
		return RecoverySet{}, err
	}
	data, err := os.ReadFile(filepath.Join(s.root, "current.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return RecoverySet{}, ErrMissing
	}
	if err != nil {
		return RecoverySet{}, err
	}
	if json.Unmarshal(data, &c) != nil {
		return RecoverySet{}, ErrCorrupt
	}
	sum, err := c.Set.checksum()
	if err != nil {
		return RecoverySet{}, err
	}
	if sum != c.SHA256 {
		return RecoverySet{}, ErrCorrupt
	}
	return c.Set, nil
}

// Cache only the paths and edges of the active points. In particular, a
// chat snapshot should not require rereading a large model chunk index.
type pointLayout struct {
	dependencies []string
	files        []string
}

func layoutOf(m Manifest) pointLayout {
	layout := pointLayout{dependencies: m.Dependencies, files: make([]string, 0, len(m.Files))}
	for _, f := range m.Files {
		name := f.Path
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			name = strings.ToLower(name)
		}
		layout.files = append(layout.files, name)
	}
	return layout
}

// A partition change (for example, moving attachments out of a parent
// dataset) can leave individually valid points that cannot be restored
// together. Refuse ambiguous file ownership before making the set current.
func validateLayout(byDataset map[string]pointLayout) error {
	visited := make(map[string]bool, len(byDataset))
	files := map[string]bool{"recovery.json": true, "recovery-set.json": true}
	var visit func(string) bool
	visit = func(id string) bool {
		if done, ok := visited[id]; ok {
			return done
		}
		layout, ok := byDataset[id]
		if !ok {
			return false
		}
		visited[id] = false
		for _, dep := range layout.dependencies {
			if !visit(dep) {
				return false
			}
		}
		visited[id] = true
		return true
	}
	for dataset := range byDataset {
		if !visit(dataset) {
			return ErrInvalid
		}
		files["."+dataset+".manifest"] = true
	}
	for _, layout := range byDataset {
		for _, name := range layout.files {
			if _, used := files[name]; used {
				return ErrInvalid
			}
			files[name] = true
			for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
				if isFile, seen := files[parent]; seen {
					if isFile {
						return ErrInvalid
					}
					break
				}
				files[parent] = false
			}
		}
	}
	return nil
}

func (s *Store) Activate(ctx context.Context, set RecoverySet) error {
	sum, err := set.checksum()
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.metadata.Lock()
	defer s.metadata.Unlock()
	current, err := s.Current(ctx)
	if err == nil {
		if old, _ := current.checksum(); old == sum {
			return nil
		}
	} else if !errors.Is(err, ErrMissing) {
		return err
	}
	byDataset := make(map[string]pointLayout, len(set.Points))
	next := make(map[string]pointLayout, len(set.Points))
	for dataset, id := range set.Points {
		p, err := s.find(ctx, dataset, id)
		if err != nil {
			return err
		}
		layout, ok := s.activeLayout[id]
		if !ok {
			m, err := s.load(p)
			if err != nil {
				return err
			}
			layout = layoutOf(m)
		}
		byDataset[dataset] = layout
		next[id] = layout
	}
	if err := validateLayout(byDataset); err != nil {
		return err
	}
	// A point that was current for years should still get its full recovery
	// window when superseded. A crash here leaves the old set protected.
	for dataset, id := range current.Points {
		if set.Points[dataset] == id {
			continue
		}
		p, err := s.find(ctx, dataset, id)
		if err != nil {
			return err
		}
		p.Superseded = s.now()
		if p.Superseded.Before(p.Created) {
			return errors.New("replica clock moved backwards")
		}
		if err := s.writeReceipt(p); err != nil {
			return err
		}
	}
	if err := atomicfile.WriteJSON(filepath.Join(s.root, "current.json"), catalog{set, sum}, 0600); err != nil {
		return err
	}
	s.activeLayout = next
	return nil
}
