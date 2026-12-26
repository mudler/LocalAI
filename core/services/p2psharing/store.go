package p2psharing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Store keeps the shares: both directions, every kind.
type Store interface {
	List(ctx context.Context) ([]Share, error)
	Get(ctx context.Context, id string) (Share, error)
	Put(ctx context.Context, s Share) error
	Delete(ctx context.Context, id string) error
}

// NewFileStore keeps the shares in a JSON file; an empty path keeps them in
// memory only.
func NewFileStore(path string) (Store, error) {
	st := &fileStore{path: path, byID: map[string]Share{}}
	if path == "" {
		return st, nil
	}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var list []Share
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("p2psharing: read %s: %w", path, err)
		}
		for _, s := range list {
			st.byID[s.ID] = s
		}
	}
	return st, nil
}

type fileStore struct {
	path string
	mu   sync.Mutex
	byID map[string]Share
}

func (f *fileStore) saveLocked() error {
	if f.path == "" {
		return nil
	}
	list := make([]Share, 0, len(f.byID))
	for _, s := range f.byID {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *fileStore) List(context.Context) ([]Share, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Share, 0, len(f.byID))
	for _, s := range f.byID {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (f *fileStore) Get(_ context.Context, id string) (Share, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.byID[id]
	if !ok {
		return Share{}, ErrNotFound
	}
	return s, nil
}

func (f *fileStore) Put(_ context.Context, s Share) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, had := f.byID[s.ID]
	f.byID[s.ID] = s
	if err := f.saveLocked(); err != nil {
		if had {
			f.byID[s.ID] = old
		} else {
			delete(f.byID, s.ID)
		}
		return err
	}
	return nil
}

func (f *fileStore) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.byID[id]
	if !ok {
		return ErrNotFound
	}
	delete(f.byID, id)
	if err := f.saveLocked(); err != nil {
		f.byID[id] = old
		return err
	}
	return nil
}
