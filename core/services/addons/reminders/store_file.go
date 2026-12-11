// SPDX-License-Identifier: MIT
package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/sdk/atomicfile"
)

// FileStore keeps the records in one JSON file, for a deployment without an
// account database. An empty path keeps them in memory.
type FileStore struct {
	path string
	mu   sync.Mutex
	st   fileState
}

type fileState struct {
	Things   []Thing   `json:"things"`
	Settings []Setting `json:"settings"`
	Marks    []Mark    `json:"marks"`
}

var _ Store = (*FileStore)(nil)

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
	return atomicfile.Write(s.path, b, 0o600)
}

// change runs f on the state and keeps the result only when it was saved, so
// a claim that is not on disk is not a claim. f reports whether it changed
// anything; the file is written only then.
func (s *FileStore) change(f func(st *fileState) bool) error {
	prev := fileState{Things: slices.Clone(s.st.Things), Settings: slices.Clone(s.st.Settings), Marks: slices.Clone(s.st.Marks)}
	if !f(&s.st) {
		return nil
	}
	if err := s.save(); err != nil {
		s.st = prev
		return errors.Join(ErrUnavailable, err)
	}
	return nil
}

// remove drops the records that match. A nil match keeps all of its kind.
func (s *FileStore) remove(things func(Thing) bool, settings func(Setting) bool, marks func(Mark) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) bool {
		n := len(st.Things) + len(st.Settings) + len(st.Marks)
		if things != nil {
			st.Things = slices.DeleteFunc(st.Things, things)
		}
		if settings != nil {
			st.Settings = slices.DeleteFunc(st.Settings, settings)
		}
		if marks != nil {
			st.Marks = slices.DeleteFunc(st.Marks, marks)
		}
		return len(st.Things)+len(st.Settings)+len(st.Marks) != n
	})
}

func (s *FileStore) PutThing(_ context.Context, t Thing, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	moved := false
	err := s.change(func(st *fileState) bool {
		i := slices.IndexFunc(st.Things, func(o Thing) bool { return o.ThingID == t.ThingID })
		if i < 0 {
			next, _ := t.replacing(nil, now)
			st.Things = append(st.Things, next)
			return true
		}
		old := st.Things[i]
		next, m := t.replacing(&old, now)
		moved = m
		// An add-on reports its state again and again.
		if reflect.DeepEqual(next, st.Things[i]) {
			return false
		}
		st.Things[i] = next
		mine := slices.DeleteFunc(slices.Clone(st.Marks), func(m Mark) bool { return m.ThingID != t.ThingID })
		st.Marks = slices.DeleteFunc(st.Marks, func(m Mark) bool { return m.ThingID == t.ThingID && next.outdated(old, m) })
		st.Marks = append(st.Marks, next.past(old, mine, now)...)
		return true
	})
	if err != nil {
		return false, err
	}
	return moved, nil
}

func (s *FileStore) DeleteThing(_ context.Context, id ThingID) ([]Mark, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var marked []Mark
	found := false
	err := s.change(func(st *fileState) bool {
		for _, m := range st.Marks {
			if m.ThingID == id {
				marked = append(marked, m)
			}
		}
		n := len(st.Things)
		st.Things = slices.DeleteFunc(st.Things, func(t Thing) bool { return t.ThingID == id })
		st.Marks = slices.DeleteFunc(st.Marks, func(m Mark) bool { return m.ThingID == id })
		found = len(st.Things) != n
		return found || len(marked) > 0
	})
	if err != nil {
		return nil, false, err
	}
	return marked, found, nil
}

func (s *FileStore) ExpireThing(_ context.Context, id ThingID) error {
	return s.remove(func(t Thing) bool { return t.ThingID == id }, nil, nil)
}

func (s *FileStore) Things(_ context.Context, addon, resource string) ([]Thing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Thing
	for _, t := range s.st.Things {
		if t.Addon == addon && t.Resource == resource {
			out = append(out, t.clean())
		}
	}
	return out, nil
}

func (s *FileStore) Thing(_ context.Context, id ThingID) (Thing, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.st.Things {
		if t.ThingID == id {
			return t.clean(), true, nil
		}
	}
	return Thing{}, false, nil
}

func (s *FileStore) ThingMarks(_ context.Context, id ThingID) ([]Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Mark
	for _, m := range s.st.Marks {
		if m.ThingID == id {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *FileStore) Count(_ context.Context, addon, resource string) (inResource, inAddon int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.st.Things {
		if t.Addon != addon {
			continue
		}
		inAddon++
		if t.Resource == resource {
			inResource++
		}
	}
	return inResource, inAddon, nil
}

func (s *FileStore) PutSetting(_ context.Context, v Setting) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v = v.clean()
	return s.change(func(st *fileState) bool {
		i := slices.IndexFunc(st.Settings, func(o Setting) bool {
			return o.User == v.User && o.Addon == v.Addon && o.Resource == v.Resource
		})
		switch {
		case i < 0:
			st.Settings = append(st.Settings, v)
		case st.Settings[i] == v:
			return false
		default:
			st.Settings[i] = v
		}
		return true
	})
}

func (s *FileStore) Setting(_ context.Context, user, addon, resource string) (Setting, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.st.Settings {
		if v.User == user && v.Addon == addon && v.Resource == resource {
			return v, true, nil
		}
	}
	return Setting{}, false, nil
}

func (s *FileStore) Settings(_ context.Context) ([]Setting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.st.Settings), nil
}

func (s *FileStore) DeleteSetting(_ context.Context, user, addon, resource string) error {
	return s.remove(nil,
		func(v Setting) bool { return v.User == user && v.Addon == addon && v.Resource == resource },
		func(m Mark) bool { return m.User == user && m.Addon == addon && m.Resource == resource })
}

func (s *FileStore) Claim(_ context.Context, m Mark) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m = m.clean()
	won := false
	err := s.change(func(st *fileState) bool {
		taken := slices.ContainsFunc(st.Marks, func(o Mark) bool {
			return o.Token == m.Token || (o.ThingID == m.ThingID && o.User == m.User && o.Kind == m.Kind && o.Due.Equal(m.Due))
		})
		if !taken {
			st.Marks = append(st.Marks, m)
			won = true
		}
		return won
	})
	if err != nil {
		return false, err
	}
	return won, nil
}

func (s *FileStore) Marks(_ context.Context, user, addon, resource string) ([]Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Mark
	for _, m := range s.st.Marks {
		if m.User == user && m.Addon == addon && m.Resource == resource {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *FileStore) AllMarks(context.Context) ([]Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.st.Marks), nil
}

func (s *FileStore) MarkByToken(_ context.Context, token string) (Mark, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.st.Marks {
		if m.Token == token {
			return m, true, nil
		}
	}
	return Mark{}, false, nil
}

func (s *FileStore) SetAgain(_ context.Context, token string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) bool {
		i := slices.IndexFunc(st.Marks, func(m Mark) bool { return m.Token == token })
		if i < 0 {
			return false
		}
		st.Marks[i].Again = stamp(at)
		return true
	})
}

func (s *FileStore) SetTold(_ context.Context, token string, chats []string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) bool {
		i := slices.IndexFunc(st.Marks, func(m Mark) bool { return m.Token == token })
		if i < 0 {
			return false
		}
		st.Marks[i].Told, st.Marks[i].ToldAt = slices.Clone(chats), stamp(at)
		return true
	})
}

func (s *FileStore) DeleteResource(_ context.Context, addon, resource string) error {
	return s.remove(
		func(t Thing) bool { return t.Addon == addon && t.Resource == resource },
		func(v Setting) bool { return v.Addon == addon && v.Resource == resource },
		func(m Mark) bool { return m.Addon == addon && m.Resource == resource })
}

func (s *FileStore) DeleteAddon(_ context.Context, addonID string) error {
	return s.remove(
		func(t Thing) bool { return t.Addon == addonID },
		func(v Setting) bool { return v.Addon == addonID },
		func(m Mark) bool { return m.Addon == addonID })
}

func (s *FileStore) DeleteUser(_ context.Context, user string) error {
	return s.remove(nil,
		func(v Setting) bool { return v.User == user },
		func(m Mark) bool { return m.User == user })
}

func (s *FileStore) DeleteMarks(_ context.Context, tokens ...string) error {
	return s.remove(nil, nil, func(m Mark) bool { return slices.Contains(tokens, m.Token) })
}

func (s *FileStore) Resources(context.Context) ([]ResourceRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ResourceRef
	add := func(addon, resource string) {
		if ref := (ResourceRef{addon, resource}); !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	for _, t := range s.st.Things {
		add(t.Addon, t.Resource)
	}
	for _, v := range s.st.Settings {
		add(v.Addon, v.Resource)
	}
	for _, m := range s.st.Marks {
		add(m.Addon, m.Resource)
	}
	return out, nil
}

func (s *FileStore) ResourceSettings(_ context.Context, addon, resource string) ([]Setting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Setting
	for _, v := range s.st.Settings {
		if v.Addon == addon && v.Resource == resource {
			out = append(out, v)
		}
	}
	return out, nil
}

func (s *FileStore) ResourceMarks(_ context.Context, addon, resource string) ([]Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Mark
	for _, m := range s.st.Marks {
		if m.Addon == addon && m.Resource == resource {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *FileStore) Addons(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, t := range s.st.Things {
		ids = append(ids, t.Addon)
	}
	for _, v := range s.st.Settings {
		ids = append(ids, v.Addon)
	}
	for _, m := range s.st.Marks {
		ids = append(ids, m.Addon)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}
