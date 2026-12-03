// SPDX-License-Identifier: MIT
package delegations

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// FileStore keeps the records in one JSON file, for a deployment with
// authentication off (no account database, one host). An empty path keeps
// them in memory.
type FileStore struct {
	path string
	mu   sync.Mutex
	st   fileState
}

type fileState struct {
	Delegations []Delegation `json:"delegations"`
	Actions     []Action     `json:"actions"`
}

func NewFileStore(path string) (*FileStore, error) {
	s := &FileStore{path: path}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.st); err != nil {
		return nil, err
	}
	return s, nil
}

// save writes through a temporary file so a crash never leaves half a file.
// The caller restores its change when save fails.
func (s *FileStore) save() error {
	if s.path == "" {
		return nil
	}
	b, err := json.Marshal(s.st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// change runs f on a copy of the state and keeps it only when it was saved.
func (s *FileStore) change(f func(st *fileState) error) error {
	prev := fileState{Delegations: slices.Clone(s.st.Delegations), Actions: slices.Clone(s.st.Actions)}
	if err := f(&s.st); err != nil {
		s.st = prev
		return err
	}
	if err := s.save(); err != nil {
		s.st = prev
		return errors.Join(ErrUnavailable, err)
	}
	return nil
}

func (s *FileStore) Get(_ context.Context, userID, addonID string) (Delegation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.st.Delegations {
		if d.UserID == userID && d.AddonID == addonID {
			return d, true, nil
		}
	}
	return Delegation{}, false, nil
}

func (s *FileStore) ByID(_ context.Context, id string) (Delegation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.st.Delegations {
		if d.ID == id {
			return d, true, nil
		}
	}
	return Delegation{}, false, nil
}

func (s *FileStore) Put(_ context.Context, userID, addonID, binding, model string, now time.Time) (Delegation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Delegation
	err := s.change(func(st *fileState) error {
		i := slices.IndexFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		if i < 0 {
			st.Delegations = append(st.Delegations, Delegation{ID: NewID(), UserID: userID, AddonID: addonID})
			i = len(st.Delegations) - 1
		}
		d := &st.Delegations[i]
		d.Binding, d.Model, d.UpdatedAt = binding, model, now.UTC()
		out = *d
		return nil
	})
	return out, err
}

func (s *FileStore) Delete(_ context.Context, userID, addonID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) error {
		st.Delegations = slices.DeleteFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		return nil
	})
}

func (s *FileStore) AddActions(_ context.Context, actions []Action) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) error {
		st.Actions = append(st.Actions, actions...)
		return nil
	})
}

func (s *FileStore) ActionByToken(_ context.Context, token string) (Action, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.st.Actions {
		if a.Token == token {
			return a, true, nil
		}
	}
	return Action{}, false, nil
}

func (s *FileStore) LatestByWord(_ context.Context, binding, chat, word string, now time.Time) (Action, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best Action
	found := false
	for _, a := range s.st.Actions {
		if a.Binding == binding && a.Chat == chat && a.Word == word && a.ConsumedAt == nil && a.ExpiresAt.After(now) &&
			(!found || a.CreatedAt.After(best.CreatedAt)) {
			best, found = a, true
		}
	}
	return best, found, nil
}

func (s *FileStore) Consume(_ context.Context, token string, who Sender, via string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	won := false
	err := s.change(func(st *fileState) error {
		i := slices.IndexFunc(st.Actions, func(a Action) bool { return a.Token == token })
		if i < 0 {
			return nil
		}
		n := st.Actions[i].Notification
		for _, a := range st.Actions {
			if a.Notification == n && (a.ConsumedAt != nil || !a.ExpiresAt.After(now)) {
				return nil
			}
		}
		at := now.UTC()
		for j := range st.Actions {
			if st.Actions[j].Notification == n {
				st.Actions[j].ConsumedAt = &at
			}
		}
		a := &st.Actions[i]
		a.Via, a.SenderID, a.SenderName, a.SenderUsername = via, who.ID, who.Name, who.Username
		won = true
		return nil
	})
	return won, err
}

func (s *FileStore) Deliver(_ context.Context, addonID string, limit int, now time.Time) ([]Action, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Action
	err := s.change(func(st *fileState) error {
		var idx []int
		for i, a := range st.Actions {
			if a.AddonID == addonID && a.Via != "" && a.DeliveredAt == nil {
				idx = append(idx, i)
			}
		}
		slices.SortFunc(idx, func(x, y int) int { return st.Actions[x].ConsumedAt.Compare(*st.Actions[y].ConsumedAt) })
		at := now.UTC()
		for _, i := range idx {
			if len(out) == limit {
				break
			}
			st.Actions[i].DeliveredAt = &at
			out = append(out, st.Actions[i])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *FileStore) Sweep(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := now.Add(-sweepAfter)
	return s.change(func(st *fileState) error {
		st.Actions = slices.DeleteFunc(st.Actions, func(a Action) bool {
			return a.ExpiresAt.Before(cut) || (a.DeliveredAt != nil && a.DeliveredAt.Before(cut))
		})
		return nil
	})
}
