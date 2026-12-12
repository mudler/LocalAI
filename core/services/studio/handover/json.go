package handover

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/xlog"
)

// jsonStore keeps the jobs in memory and, with a directory, in the file
// handovers.json, rewritten atomically after every change. The lock is
// in-process only: one process owns the directory, so a cluster uses the GORM
// store.
type jsonStore struct {
	mu   sync.Mutex
	path string
	// jobs holds each job encoded, so that no caller can reach into the store
	// through a slice of a Job.
	jobs map[string]json.RawMessage
}

// NewJSON returns a Store. With an empty dir it keeps everything in memory.
func NewJSON(dir string) (Store, error) {
	s := &jsonStore{jobs: map[string]json.RawMessage{}}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s.path = filepath.Join(dir, "handovers.json")
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.jobs); err != nil {
		return nil, fmt.Errorf("handover: read %s: %w", s.path, err)
	}
	// A file that holds null leaves the map nil, and a write to it panics.
	if s.jobs == nil {
		s.jobs = map[string]json.RawMessage{}
	}
	return s, nil
}

// put stores raw under id, or removes id when raw is nil, and undoes that when
// the file cannot be written. The caller holds the lock.
func (s *jsonStore) put(id string, raw json.RawMessage) error {
	old, had := s.jobs[id]
	if raw == nil {
		delete(s.jobs, id)
	} else {
		s.jobs[id] = raw
	}
	if s.path == "" {
		return nil
	}
	err := atomicfile.WriteJSON(s.path, s.jobs, 0o600)
	if err != nil {
		if had {
			s.jobs[id] = old
		} else {
			delete(s.jobs, id)
		}
	}
	return err
}

// list returns the jobs that keep accepts, oldest first. The caller holds the
// lock.
func (s *jsonStore) list(keep func(Job) bool) ([]Job, error) {
	out := []Job{}
	for id, raw := range s.jobs {
		j, err := decode(raw)
		if err != nil {
			// One record that cannot be read must not stop the server from
			// running the others.
			xlog.Warn("handover: skipping a job that cannot be read", "id", id)
			continue
		}
		if keep(j) {
			out = append(out, j)
		}
	}
	slices.SortFunc(out, func(a, b Job) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (s *jsonStore) locked(keep func(Job) bool) ([]Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list(keep)
}

func (s *jsonStore) Add(_ context.Context, j Job, limit int) error {
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[j.ID]; ok {
		return fmt.Errorf("handover: job %s exists", j.ID)
	}
	open, err := s.list(func(x Job) bool { return x.Owner == j.Owner && !x.State.Final() })
	if err != nil {
		return err
	}
	inConversation, codeTaken := 0, false
	for _, x := range open {
		if x.Route == j.Route && (j.Route != Route{} || x.ParentChat == j.ParentChat) {
			inConversation++
		}
		codeTaken = codeTaken || (j.Code != "" && x.Code == j.Code)
	}
	if inConversation >= limit {
		return ErrLimit
	}
	if codeTaken {
		return ErrCodeTaken
	}
	return s.put(j.ID, raw)
}

func (s *jsonStore) get(id string) (Job, error) {
	raw, ok := s.jobs[id]
	if !ok {
		return Job{}, ErrNotFound
	}
	return decode(raw)
}

func (s *jsonStore) Get(_ context.Context, id string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(id)
}

func (s *jsonStore) ByWorker(_ context.Context, owner, workerChat string) (Job, error) {
	found, err := s.locked(func(j Job) bool { return j.Owner == owner && j.WorkerChat == workerChat })
	if err != nil {
		return Job{}, err
	}
	if len(found) == 0 {
		return Job{}, ErrNotFound
	}
	return found[len(found)-1], nil
}

func (s *jsonStore) Update(_ context.Context, id string, change func(*Job) error) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.get(id)
	if err != nil {
		return Job{}, err
	}
	// A second copy: change may write into the slices of the first.
	next, err := s.get(id)
	if err != nil {
		return Job{}, err
	}
	if err := change(&next); err != nil {
		return Job{}, err
	}
	keepIdentity(&next, cur)
	if err := checkRevive(cur, next); err != nil {
		return Job{}, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return Job{}, err
	}
	if err := s.put(id, raw); err != nil {
		return Job{}, err
	}
	return decode(raw)
}

func (s *jsonStore) ListRoute(_ context.Context, owner string, r Route) ([]Job, error) {
	return s.locked(func(j Job) bool { return j.Owner == owner && j.Route == r })
}

func (s *jsonStore) ListParent(_ context.Context, owner, chatID string) ([]Job, error) {
	return s.locked(func(j Job) bool { return j.Owner == owner && j.ParentChat == chatID })
}

func (s *jsonStore) Working(context.Context) ([]Job, error) {
	return s.locked(Job.working)
}

func (s *jsonStore) Prune(_ context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.list(func(j Job) bool { return !j.working() && !j.Ended.IsZero() && j.Ended.Before(before) })
	if err != nil {
		return err
	}
	for _, j := range old {
		if err := s.put(j.ID, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *jsonStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[id]; !ok {
		return nil
	}
	return s.put(id, nil)
}
