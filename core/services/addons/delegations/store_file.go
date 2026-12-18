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
	// Conversations is absent from a file of an older release.
	Conversations []Conversation  `json:"conversations,omitempty"`
	Deliveries    []PlaceDelivery `json:"deliveries,omitempty"`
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
// f reports whether it changed anything; the file is written only then, so a
// poll that finds nothing does not rewrite it.
func (s *FileStore) change(f func(st *fileState) (bool, error)) error {
	prev := fileState{Delegations: slices.Clone(s.st.Delegations), Actions: slices.Clone(s.st.Actions), Conversations: slices.Clone(s.st.Conversations), Deliveries: slices.Clone(s.st.Deliveries)}
	changed, err := f(&s.st)
	if err != nil {
		s.st = prev
		return err
	}
	if !changed {
		return nil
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
	err := s.change(func(st *fileState) (bool, error) {
		i := slices.IndexFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		if i < 0 {
			st.Delegations = append(st.Delegations, Delegation{ID: NewID(), UserID: userID, AddonID: addonID})
			i = len(st.Delegations) - 1
		}
		d := &st.Delegations[i]
		d.touch(stamp(now))
		d.Binding, d.Model = binding, model
		out = *d
		return true, nil
	})
	return out, err
}

func (s *FileStore) SetAgent(ctx context.Context, userID, addonID, agent string, choice AgentChoice, now time.Time) (Delegation, error) {
	return s.SetAgents(ctx, userID, addonID, []DelegatedAgent{{Agent: agent, Tools: choice.Tools, Acts: choice.Acts}}, now)
}

func (s *FileStore) SetAgents(_ context.Context, userID, addonID string, agents []DelegatedAgent, now time.Time, opts ...SetOption) (Delegation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Delegation
	err := s.change(func(st *fileState) (bool, error) {
		i := slices.IndexFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		if i < 0 {
			st.Delegations = append(st.Delegations, Delegation{ID: NewID(), UserID: userID, AddonID: addonID})
			i = len(st.Delegations) - 1
		}
		d := &st.Delegations[i]
		d.choose(agents, stamp(now), opts)
		out = *d
		return true, nil
	})
	return out, err
}

func (s *FileStore) RemoveChannel(_ context.Context, userID, addonID, binding, channel string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		i := slices.IndexFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		if i < 0 {
			return false, nil
		}
		d := st.Delegations[i]
		if !d.removeChannel(stamp(now), binding, channel) {
			return false, nil
		}
		st.Delegations[i] = d
		return true, nil
	})
}

func (s *FileStore) ChangePlaces(_ context.Context, userID, addonID string, now time.Time, change func([]Connection) ([]Connection, error)) (Delegation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Delegation
	err := s.change(func(st *fileState) (bool, error) {
		i := slices.IndexFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		d := Delegation{ID: NewID(), UserID: userID, AddonID: addonID}
		if i >= 0 {
			d = st.Delegations[i]
		}
		if err := d.changePlaces(stamp(now), change); err != nil {
			return false, err
		}
		switch {
		case i >= 0:
			st.Delegations[i] = d
		case len(d.Places()) > 0:
			st.Delegations = append(st.Delegations, d)
		default:
			return false, nil
		}
		var mine, others []PlaceDelivery
		for _, p := range st.Deliveries {
			if p.UserID == userID && p.AddonID == addonID {
				mine = append(mine, p)
			} else {
				others = append(others, p)
			}
		}
		st.Deliveries = append(others, d.settleDeliveries(mine)...)
		out = d
		return true, nil
	})
	return out, err
}

func (s *FileStore) Delete(_ context.Context, userID, addonID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		n := len(st.Delegations)
		st.Delegations = slices.DeleteFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID })
		m := len(st.Conversations)
		st.Conversations = slices.DeleteFunc(st.Conversations, func(c Conversation) bool { return c.UserID == userID && c.AddonID == addonID })
		k := len(st.Deliveries)
		st.Deliveries = slices.DeleteFunc(st.Deliveries, func(p PlaceDelivery) bool { return p.UserID == userID && p.AddonID == addonID })
		return len(st.Delegations) != n || len(st.Conversations) != m || len(st.Deliveries) != k, nil
	})
}

func (s *FileStore) Conversation(_ context.Context, d Delegation, chatID string, now time.Time) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Conversation
	err := s.change(func(st *fileState) (bool, error) {
		if i := slices.IndexFunc(st.Conversations, func(c Conversation) bool { return c.Delegation == d.ID && c.ChatID == chatID }); i >= 0 {
			out = st.Conversations[i]
			return false, nil
		}
		out = newConversation(d, chatID, now)
		st.Conversations = append(st.Conversations, out)
		return true, nil
	})
	return out, err
}

func (s *FileStore) ConversationByHandle(_ context.Context, handle string) (Conversation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.st.Conversations {
		if c.Handle == handle {
			return c, true, nil
		}
	}
	return Conversation{}, false, nil
}

func (s *FileStore) deleteConversationsWhere(match func(Conversation) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		n := len(st.Conversations)
		st.Conversations = slices.DeleteFunc(st.Conversations, match)
		return len(st.Conversations) != n, nil
	})
}

func (s *FileStore) DeleteConversation(_ context.Context, handle string) error {
	return s.deleteConversationsWhere(func(c Conversation) bool { return c.Handle == handle })
}

func (s *FileStore) DeleteConversations(_ context.Context, delegationID string) error {
	return s.deleteConversationsWhere(func(c Conversation) bool { return c.Delegation == delegationID })
}

func (s *FileStore) AddActions(_ context.Context, actions []Action) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		st.Actions = append(st.Actions, actions...)
		return len(actions) > 0, nil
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
	err := s.change(func(st *fileState) (bool, error) {
		i := slices.IndexFunc(st.Actions, func(a Action) bool { return a.Token == token })
		if i < 0 {
			return false, nil
		}
		n := st.Actions[i].Notification
		for _, a := range st.Actions {
			if a.Notification == n && (a.ConsumedAt != nil || !a.ExpiresAt.After(now)) {
				return false, nil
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
		a.SenderOwner = &who.Owner
		won = true
		return true, nil
	})
	return won, err
}

func (s *FileStore) Pending(_ context.Context, addonID string, limit int) ([]Action, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Action
	for _, a := range s.st.Actions {
		if a.AddonID == addonID && a.Via != "" && a.DeliveredAt == nil {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(x, y Action) int { return x.ConsumedAt.Compare(*y.ConsumedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *FileStore) Ack(_ context.Context, addonID string, notifications []string, now time.Time) error {
	if len(notifications) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		at, changed := now.UTC(), false
		for i := range st.Actions {
			a := &st.Actions[i]
			if a.AddonID == addonID && a.Via != "" && a.DeliveredAt == nil && slices.Contains(notifications, a.Notification) {
				a.DeliveredAt, changed = &at, true
			}
		}
		return changed, nil
	})
}

func (s *FileStore) DeleteNotification(_ context.Context, notification string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		n := len(st.Actions)
		st.Actions = slices.DeleteFunc(st.Actions, func(a Action) bool { return a.Notification == notification })
		return len(st.Actions) != n, nil
	})
}

func (s *FileStore) DeleteNotificationOn(_ context.Context, notification, binding string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		n := len(st.Actions)
		st.Actions = slices.DeleteFunc(st.Actions, func(a Action) bool { return a.Notification == notification && a.Binding == binding })
		return len(st.Actions) != n, nil
	})
}

func (s *FileStore) Addons(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, d := range s.st.Delegations {
		ids = append(ids, d.AddonID)
	}
	for _, a := range s.st.Actions {
		ids = append(ids, a.AddonID)
	}
	return uniq(ids), nil
}

func (s *FileStore) DeleteAddon(_ context.Context, addonID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		n, m, k := len(st.Delegations), len(st.Actions), len(st.Conversations)
		st.Conversations = slices.DeleteFunc(st.Conversations, func(c Conversation) bool { return c.AddonID == addonID })
		st.Delegations = slices.DeleteFunc(st.Delegations, func(d Delegation) bool { return d.AddonID == addonID })
		st.Actions = slices.DeleteFunc(st.Actions, func(a Action) bool { return a.AddonID == addonID })
		// Rows only exist beside a delegation, so the counts below save them.
		st.Deliveries = slices.DeleteFunc(st.Deliveries, func(p PlaceDelivery) bool { return p.AddonID == addonID })
		return len(st.Delegations) != n || len(st.Actions) != m || len(st.Conversations) != k, nil
	})
}

func (s *FileStore) Sweep(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut, unread := now.Add(-sweepAfter), now.Add(-unreadAfter)
	return s.change(func(st *fileState) (bool, error) {
		n := len(st.Actions)
		st.Actions = slices.DeleteFunc(st.Actions, func(a Action) bool {
			return (a.Via == "" && a.ExpiresAt.Before(cut)) ||
				(a.DeliveredAt != nil && a.DeliveredAt.Before(cut)) ||
				(a.Via != "" && a.ConsumedAt != nil && a.ConsumedAt.Before(unread))
		})
		return len(st.Actions) != n, nil
	})
}
