package triggers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
)

// jsonStore keeps triggers, runs and the Runner's state in memory and, with a
// directory, in the file triggers.json (rewritten atomically after every
// change). One process owns the directory: the lock is in-process only, so a
// cluster uses the GORM store.
type jsonStore struct {
	mu   sync.Mutex
	path string // empty: memory only
	d    jsonData
}

type jsonData struct {
	Triggers map[string]Trigger     `json:"triggers"`
	Runs     []Run                  `json:"runs"` // in claim order
	Cursor   int64                  `json:"cursor"`
	HasCur   bool                   `json:"has_cursor"`
	LastDue  map[string]time.Time   `json:"last_due"`
	Events   map[string]EventCursor `json:"events,omitempty"`
}

// NewJSON returns a Store. With an empty dir it keeps everything in memory.
func NewJSON(dir string) (Store, error) {
	s := &jsonStore{d: jsonData{Triggers: map[string]Trigger{}, LastDue: map[string]time.Time{}}}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s.path = filepath.Join(dir, "triggers.json")
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.d); err != nil {
		return nil, fmt.Errorf("triggers: read %s: %w", s.path, err)
	}
	if s.d.Triggers == nil {
		s.d.Triggers = map[string]Trigger{}
	}
	if s.d.LastDue == nil {
		s.d.LastDue = map[string]time.Time{}
	}
	return s, nil
}

func (s *jsonStore) save() error {
	if s.path == "" {
		return nil
	}
	return atomicfile.WriteJSON(s.path, s.d, 0o600)
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

func normTrigger(t Trigger) Trigger {
	t.Since, t.OutcomeAt = utc(t.Since), utc(t.OutcomeAt)
	if t.Watch != nil {
		w := *t.Watch
		t.Watch = &w
	}
	if t.Reminder != nil {
		r := *t.Reminder
		r.Anchor, r.At, r.SnoozedTo, r.Skipped = utc(r.Anchor), utc(r.At), utc(r.SnoozedTo), utc(r.Skipped)
		t.Reminder = &r
	}
	t.Route.ProposedAt, t.Route.Expires, t.Route.Until = utc(t.Route.ProposedAt), utc(t.Route.Expires), utc(t.Route.Until)
	return t
}

func normRun(r Run) Run {
	r.Due, r.Started, r.Ended = utc(r.Due), utc(r.Started), utc(r.Ended)
	return r
}

func (s *jsonStore) PutTrigger(_ context.Context, t Trigger) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.IsReminder() {
		for id, o := range s.d.Triggers {
			if id != t.ID && o.IsReminder() && o.Reminder.ParentID == t.Reminder.ParentID && o.Reminder.Key == t.Reminder.Key {
				return ErrDuplicate
			}
		}
		// Compare and set the version, as the database store does.
		var stored int64
		if o, ok := s.d.Triggers[t.ID]; ok && o.Reminder != nil && !o.IsChange() {
			stored = o.Reminder.Rev
		}
		if _, ok := s.d.Triggers[t.ID]; ok && stored != t.Reminder.Rev {
			return ErrConflict
		}
		rem := *t.Reminder
		rem.Rev = stored + 1
		t.Reminder = &rem
	}
	old, had := s.d.Triggers[t.ID]
	s.d.Triggers[t.ID] = copyTrigger(t)
	if err := s.save(); err != nil {
		if had {
			s.d.Triggers[t.ID] = old
		} else {
			delete(s.d.Triggers, t.ID)
		}
		return err
	}
	return nil
}

func (s *jsonStore) SetOutcome(_ context.Context, id, from, to string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.d.Triggers[id]
	if !ok || old.Outcome != from {
		return false, nil
	}
	t := old
	t.Outcome, t.OutcomeAt = to, utc(at)
	s.d.Triggers[id] = t
	if err := s.save(); err != nil {
		s.d.Triggers[id] = old
		return false, err
	}
	return true, nil
}

func (s *jsonStore) DeleteTrigger(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.d
	old := jsonData{Triggers: map[string]Trigger{}, LastDue: map[string]time.Time{}, Runs: append([]Run(nil), d.Runs...), Cursor: d.Cursor, HasCur: d.HasCur}
	maps.Copy(old.Triggers, d.Triggers)
	maps.Copy(old.LastDue, d.LastDue)
	delete(s.d.Triggers, id)
	delete(s.d.LastDue, id)
	kept := s.d.Runs[:0:0]
	for _, r := range s.d.Runs {
		if r.TriggerID != id {
			kept = append(kept, r)
		}
	}
	s.d.Runs = kept
	if err := s.save(); err != nil {
		s.d = old
		return err
	}
	return nil
}

func (s *jsonStore) GetTrigger(_ context.Context, id string) (Trigger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.d.Triggers[id]
	if !ok {
		return Trigger{}, ErrNotFound
	}
	return copyTrigger(t), nil
}

func (s *jsonStore) triggersWhere(keep func(Trigger) bool, less func(a, b Trigger) bool) []Trigger {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Trigger
	for _, t := range s.d.Triggers {
		if keep(t) {
			out = append(out, copyTrigger(t))
		}
	}
	sort.Slice(out, func(i, j int) bool { return less(out[i], out[j]) })
	return out
}

func (s *jsonStore) ListTriggers(_ context.Context, owner string) ([]Trigger, error) {
	return s.triggersWhere(func(t Trigger) bool { return t.Owner == owner }, func(a, b Trigger) bool {
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	}), nil
}

func (s *jsonStore) AllTriggers(context.Context) ([]Trigger, error) {
	return s.triggersWhere(func(Trigger) bool { return true }, func(a, b Trigger) bool {
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	}), nil
}

func (s *jsonStore) EnabledTriggers(context.Context) ([]Trigger, error) {
	return s.triggersWhere(func(t Trigger) bool { return t.Enabled }, func(a, b Trigger) bool { return a.ID < b.ID }), nil
}

func (s *jsonStore) Claim(_ context.Context, r Run) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.d.Runs {
		if x.TriggerID == r.TriggerID && x.DueKey == r.DueKey {
			return false, nil
		}
	}
	for _, x := range s.d.Runs {
		if x.ID == r.ID {
			return false, fmt.Errorf("triggers: run %s already exists", r.ID)
		}
	}
	s.d.Runs = append(s.d.Runs, normRun(r))
	if err := s.save(); err != nil {
		s.d.Runs = s.d.Runs[:len(s.d.Runs)-1]
		return false, err
	}
	return true, nil
}

func (s *jsonStore) GetRun(_ context.Context, id string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.d.Runs {
		if r.ID == id {
			return r, nil
		}
	}
	return Run{}, ErrNotFound
}

func (s *jsonStore) SetRunStatus(_ context.Context, r Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.d.Runs {
		if x.ID != r.ID {
			continue
		}
		prev := x
		x.Status, x.Reason, x.ChatID, x.Started, x.Ended, x.Tokens = r.Status, r.Reason, r.ChatID, utc(r.Started), utc(r.Ended), r.Tokens
		s.d.Runs[i] = x
		if err := s.save(); err != nil {
			s.d.Runs[i] = prev
			return err
		}
		return nil
	}
	return ErrNotFound
}

func (s *jsonStore) AppendRunPayload(_ context.Context, runID, payload string, keep int, trace string, hops int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.d.Runs {
		if x.ID != runID {
			continue
		}
		if x.Status != StatusQueued {
			return ErrNotFound
		}
		prev := x
		x.Payload = MergePayload(x.Payload, payload, keep)
		if hops > x.Hops {
			x.Trace, x.Hops = trace, hops
		}
		s.d.Runs[i] = x
		if err := s.save(); err != nil {
			s.d.Runs[i] = prev
			return err
		}
		return nil
	}
	return ErrNotFound
}

func (s *jsonStore) ClearRunPayload(_ context.Context, runID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range s.d.Runs {
		if x.ID != runID {
			continue
		}
		if x.Payload == "" {
			return nil
		}
		prev := x
		x.Payload = ""
		s.d.Runs[i] = x
		if err := s.save(); err != nil {
			s.d.Runs[i] = prev
			return err
		}
		return nil
	}
	return ErrNotFound
}

func (s *jsonStore) LastStarted(_ context.Context, triggerID string) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var last time.Time
	for _, x := range s.d.Runs {
		if x.TriggerID == triggerID && x.Started.After(last) {
			last = x.Started
		}
	}
	return last, nil
}

func (s *jsonStore) ListRuns(_ context.Context, triggerID string, limit int) ([]Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Run
	for i := len(s.d.Runs) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if s.d.Runs[i].TriggerID == triggerID {
			out = append(out, s.d.Runs[i])
		}
	}
	return out, nil
}

func (s *jsonStore) PruneRuns(_ context.Context, triggerID string, p Retention) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	drop := make([]bool, len(s.d.Runs))
	n, finished := 0, 0
	for i := len(s.d.Runs) - 1; i >= 0; i-- { // newest claim first
		r := s.d.Runs[i]
		if r.TriggerID != triggerID || !r.Status.Final() {
			continue
		}
		finished++
		if p.expires(r.Due) || (p.Keep > 0 && finished > p.Keep && !p.protects(r.Due)) {
			drop[i] = true
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	prev := s.d.Runs
	kept := make([]Run, 0, len(prev)-n)
	for i, r := range prev {
		if !drop[i] {
			kept = append(kept, r)
		}
	}
	s.d.Runs = kept
	if err := s.save(); err != nil {
		s.d.Runs = prev
		return 0, err
	}
	return n, nil
}

func (s *jsonStore) byStatus(st Status) []Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Run
	for _, r := range s.d.Runs {
		if r.Status == st {
			out = append(out, r)
		}
	}
	return out
}

func (s *jsonStore) RunningRuns(context.Context) ([]Run, error) {
	return s.byStatus(StatusRunning), nil
}
func (s *jsonStore) QueuedRuns(context.Context) ([]Run, error) { return s.byStatus(StatusQueued), nil }

func (s *jsonStore) RunByKey(_ context.Context, triggerID, dueKey string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.d.Runs {
		if r.TriggerID == triggerID && r.DueKey == dueKey {
			return r, nil
		}
	}
	return Run{}, ErrNotFound
}

func (s *jsonStore) RunByChat(_ context.Context, chatID string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.d.Runs {
		if chatID != "" && r.ChatID == chatID {
			return r, nil
		}
	}
	return Run{}, ErrNotFound
}

func (s *jsonStore) CountHandledSince(_ context.Context, triggerID string, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.d.Runs {
		if r.TriggerID == triggerID && r.Status == StatusHandled && !r.Due.Before(since) {
			n++
		}
	}
	return n, nil
}

func (s *jsonStore) CountRunsSince(_ context.Context, triggerID string, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.d.Runs {
		if r.TriggerID == triggerID && r.Status != StatusSkipped && r.Status != StatusHandled && !r.Due.Before(since) {
			n++
		}
	}
	return n, nil
}

func (s *jsonStore) Cursor(context.Context) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Cursor, s.d.HasCur, nil
}

func (s *jsonStore) SetCursor(_ context.Context, rev int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prevRev, prevHas := s.d.Cursor, s.d.HasCur
	s.d.Cursor, s.d.HasCur = rev, true
	if err := s.save(); err != nil {
		s.d.Cursor, s.d.HasCur = prevRev, prevHas
		return err
	}
	return nil
}

func (s *jsonStore) LastDue(_ context.Context, id string) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.LastDue[id], nil
}

func (s *jsonStore) SetLastDue(_ context.Context, id string, t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.d.LastDue[id]
	s.d.LastDue[id] = utc(t)
	if err := s.save(); err != nil {
		if had {
			s.d.LastDue[id] = prev
		} else {
			delete(s.d.LastDue, id)
		}
		return err
	}
	return nil
}

func (s *jsonStore) EventCursors(_ context.Context) ([]EventCursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Collect(maps.Values(s.d.Events))
	sortCursors(out)
	return out, nil
}

func (s *jsonStore) PutEventCursor(_ context.Context, c EventCursor) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Polled, c.Next, c.FailingSince = utc(c.Polled), utc(c.Next), utc(c.FailingSince)
	return s.setCursor(c.Key, &c)
}

func (s *jsonStore) DeleteEventCursor(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setCursor(key, nil)
}

// setCursor writes or removes one cursor and puts it back when the file
// cannot be written. The caller holds mu.
func (s *jsonStore) setCursor(key string, c *EventCursor) error {
	prev, had := s.d.Events[key]
	if s.d.Events == nil {
		s.d.Events = map[string]EventCursor{}
	}
	if c == nil {
		delete(s.d.Events, key)
	} else {
		s.d.Events[key] = *c
	}
	if err := s.save(); err != nil {
		if had {
			s.d.Events[key] = prev
		} else {
			delete(s.d.Events, key)
		}
		return err
	}
	return nil
}

func (s *jsonStore) ReminderByKey(_ context.Context, parentID, key string) (Trigger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.d.Triggers {
		if t.IsReminder() && t.Reminder.ParentID == parentID && t.Reminder.Key == key {
			return copyTrigger(t), nil
		}
	}
	return Trigger{}, ErrNotFound
}

func (s *jsonStore) Reminders(_ context.Context, parentID string) ([]Trigger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Trigger
	for _, t := range s.d.Triggers {
		if t.IsReminder() && t.Reminder.ParentID == parentID {
			out = append(out, copyTrigger(t))
		}
	}
	slices.SortFunc(out, func(a, b Trigger) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// copyTrigger gives a trigger that shares no pointer and no slice with t, so
// a caller that changes a trigger it read or wrote does not change the store.
func copyTrigger(t Trigger) Trigger {
	t = normTrigger(t)
	t.Matches, t.Acts = slices.Clone(t.Matches), slices.Clone(t.Acts)
	t.Conditions, t.Fields = slices.Clone(t.Conditions), slices.Clone(t.Fields)
	t.Setup = maps.Clone(t.Setup)
	if t.Capture != nil {
		c := *t.Capture
		t.Capture = &c
	}
	if t.Watch != nil {
		t.Watch.Types = slices.Clone(t.Watch.Types)
	}
	if t.Reminder != nil {
		t.Reminder.Following = slices.Clone(t.Reminder.Following)
	}
	return t
}
