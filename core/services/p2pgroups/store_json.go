package p2pgroups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// JSONFileName is the file of the JSON store.
const JSONFileName = "p2p-groups.json"

type jsonStore struct {
	mu   sync.Mutex
	path string
}

type diskFile struct {
	Version int              `json:"version"`
	Groups  map[string]Group `json:"groups"`
}

// NewJSONStore returns a store that keeps the groups in one file of dir (mode
// 0600, rewritten atomically). It reads the file on every call and keeps
// nothing in memory; one process owns the directory. An empty dir keeps the
// groups in memory only, for tests.
func NewJSONStore(dir string) (Store, error) {
	if dir == "" {
		return &memStore{groups: map[string]Group{}}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("p2pgroups: %w", err)
	}
	return &jsonStore{path: filepath.Join(dir, JSONFileName)}, nil
}

func (s *jsonStore) load() (diskFile, error) {
	f := diskFile{Version: 1, Groups: map[string]Group{}}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, fmt.Errorf("p2pgroups: read %s: %w", s.path, err)
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("p2pgroups: parse %s: %w", s.path, err)
	}
	if f.Groups == nil {
		f.Groups = map[string]Group{}
	}
	return f, nil
}

func (s *jsonStore) save(f diskFile) error {
	return atomicfile.WriteJSON(s.path, f, 0o600)
}

func sortedGroups(m map[string]Group) []Group {
	out := make([]Group, 0, len(m))
	for _, g := range m {
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Group) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *jsonStore) List(context.Context) ([]Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	return sortedGroups(f.Groups), nil
}

func (s *jsonStore) Get(_ context.Context, id string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return Group{}, err
	}
	g, ok := f.Groups[id]
	if !ok {
		return Group{}, ErrNotFound
	}
	return g, nil
}

func (s *jsonStore) Save(_ context.Context, g Group) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	f.Groups[g.ID] = g
	return s.save(f)
}

func (s *jsonStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	if _, ok := f.Groups[id]; !ok {
		return ErrNotFound
	}
	delete(f.Groups, id)
	return s.save(f)
}

// memStore keeps the groups in memory.
type memStore struct {
	mu     sync.Mutex
	groups map[string]Group
}

func (s *memStore) List(context.Context) ([]Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sortedGroups(s.groups), nil
}

func (s *memStore) Get(_ context.Context, id string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.groups[id]
	if !ok {
		return Group{}, ErrNotFound
	}
	return g, nil
}

func (s *memStore) Save(_ context.Context, g Group) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groups[g.ID] = g
	return nil
}

func (s *memStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[id]; !ok {
		return ErrNotFound
	}
	delete(s.groups, id)
	return nil
}
