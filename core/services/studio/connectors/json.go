package connectors

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/LocalAI/pkg/fsperm"
	"github.com/mudler/xlog"
)

// jsonStore keeps everything in memory and, with a directory, in connectors.json
// (mode 0600, rewritten atomically). The sealing key is the file connectors.key
// (mode 0600): a key file that others can read is refused. One process owns the
// directory; a cluster uses the GORM store.
type jsonStore struct {
	bindingFence

	mu      sync.Mutex
	path    string
	keyPath string
	key     []byte
	d       jsonData
}

type jsonData struct {
	Restores map[string]json.RawMessage `json:"restores,omitempty"`
	Bindings map[string]Binding         `json:"bindings"`
	Offsets  map[string]int64           `json:"offsets"`
	Senders  map[string][]Sender        `json:"senders"`
	// Known are the groups and channels of each binding, newest first.
	Known    map[string][]KnownChat `json:"knownChats,omitempty"`
	Chats    map[string]string      `json:"chats"` // binding + "\x00" + sender
	Pairings map[string]Pairing     `json:"pairings,omitempty"`
	// Migrations are the one-time migrations that ran or are running.
	Migrations map[string]migrationRecord `json:"migrations,omitempty"`
	// Grants, OAuthClients and LoginStates are the OAuth records (by binding,
	// add-on and state hash). A file written before them has none.
	Grants       map[string]Grant       `json:"grants,omitempty"`
	OAuthClients map[string]OAuthClient `json:"oauthClients,omitempty"`
	LoginStates  map[string]LoginState  `json:"loginStates,omitempty"`
}

type migrationRecord struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Done     bool      `json:"done"`
}

func newData() jsonData {
	return jsonData{Bindings: map[string]Binding{}, Offsets: map[string]int64{}, Senders: map[string][]Sender{}, Known: map[string][]KnownChat{}, Chats: map[string]string{}, Pairings: map[string]Pairing{}, Migrations: map[string]migrationRecord{},
		Grants: map[string]Grant{}, OAuthClients: map[string]OAuthClient{}, LoginStates: map[string]LoginState{}}
}

// NewJSON returns a Store. With an empty dir it keeps everything in memory.
func NewJSON(dir string) (Store, error) {
	s := &jsonStore{d: newData()}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s.path, s.keyPath = filepath.Join(dir, "connectors.json"), filepath.Join(dir, "connectors.key")
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.d); err != nil {
		return nil, fmt.Errorf("connectors: read %s: %w", s.path, err)
	}
	if s.d.Bindings == nil {
		s.d = newData()
	}
	if s.d.Pairings == nil {
		s.d.Pairings = map[string]Pairing{}
	}
	if s.d.Migrations == nil {
		s.d.Migrations = map[string]migrationRecord{}
	}
	if s.d.Grants == nil {
		s.d.Grants = map[string]Grant{}
	}
	if s.d.OAuthClients == nil {
		s.d.OAuthClients = map[string]OAuthClient{}
	}
	if s.d.LoginStates == nil {
		s.d.LoginStates = map[string]LoginState{}
	}
	return s, nil
}

func (s *jsonStore) save() error {
	if s.path == "" {
		return nil
	}
	return atomicfile.WriteJSON(s.path, s.d, 0o600)
}

func (s *jsonStore) PutBinding(_ context.Context, b Binding) error {
	if !s.beginWrite(b.ID, b.AddonID) {
		return ErrRecoveryHeld
	}
	defer s.endWrite()
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.d.Bindings[b.ID]
	s.d.Bindings[b.ID] = b.clone()
	if err := s.save(); err != nil {
		if had {
			s.d.Bindings[b.ID] = old
		} else {
			delete(s.d.Bindings, b.ID)
		}
		return err
	}
	return nil
}

func (s *jsonStore) GetBinding(_ context.Context, id string) (Binding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.d.Bindings[id]
	if !ok {
		return Binding{}, ErrNotFound
	}
	return b.clone(), nil
}

func (s *jsonStore) list(keep func(Binding) bool) []Binding {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Binding
	for _, b := range s.d.Bindings {
		if keep(b) {
			out = append(out, b.clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *jsonStore) ListBindings(_ context.Context, owner string) ([]Binding, error) {
	return s.list(func(b Binding) bool { return b.Owner == owner }), nil
}

func (s *jsonStore) AllBindings(context.Context) ([]Binding, error) {
	return s.list(func(Binding) bool { return true }), nil
}

func (s *jsonStore) EnabledBindings(context.Context) ([]Binding, error) {
	return s.list(func(b Binding) bool { return b.Enabled }), nil
}

func (s *jsonStore) DeleteBinding(_ context.Context, id string) error {
	if !s.beginWrite(id, "") {
		return ErrRecoveryHeld
	}
	defer s.endWrite()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.d.Bindings, id)
	delete(s.d.Offsets, id)
	delete(s.d.Senders, id)
	delete(s.d.Known, id)
	delete(s.d.Pairings, id)
	delete(s.d.Grants, id)
	for h, st := range s.d.LoginStates {
		if st.Binding == id {
			delete(s.d.LoginStates, h)
		}
	}
	for k := range s.d.Chats {
		if len(k) > len(id) && k[:len(id)+1] == id+"\x00" {
			delete(s.d.Chats, k)
		}
	}
	return s.save()
}

func (s *jsonStore) Offset(_ context.Context, id string) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	off, ok := s.d.Offsets[id]
	return off, ok, nil
}

func (s *jsonStore) SetOffset(_ context.Context, id string, offset int64) error {
	if !s.beginWrite(id, "") {
		return ErrRecoveryHeld
	}
	defer s.endWrite()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Offsets[id] = offset
	return s.save()
}

func (s *jsonStore) RecordSender(_ context.Context, binding, senderID, name string, allowed bool, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.d.Senders[binding]
	found := false
	for i := range list {
		if list[i].ID == senderID {
			list[i].Count++
			list[i].Name, list[i].Last, list[i].Allowed = name, at.UTC(), allowed
			found = true
		}
	}
	if !found {
		list = append(list, Sender{Binding: binding, ID: senderID, Name: name, Count: 1, First: at.UTC(), Last: at.UTC(), Allowed: allowed})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Last.After(list[j].Last) })
	if len(list) > MaxSendersKept {
		list = list[:MaxSendersKept]
	}
	s.d.Senders[binding] = list
	return s.save()
}

// NoteSender keeps the chat of the last message of a sender and the reason it
// was ignored, on the entry that RecordSender made.
func (s *jsonStore) NoteSender(_ context.Context, binding, senderID string, n SenderNote) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.d.Senders[binding]
	for i := range list {
		if list[i].ID == senderID {
			list[i].Chat, list[i].ChatName, list[i].Reason = n.Chat, n.ChatName, n.Reason
			if n.Direct && n.Chat != "" {
				list[i].DirectChat = n.Chat
			}
			return s.save()
		}
	}
	return nil
}

func (s *jsonStore) NoteChat(_ context.Context, k KnownChat) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.d.Known[k.Binding]
	k.LastSeen = k.LastSeen.UTC()
	if i := slices.IndexFunc(list, func(o KnownChat) bool { return o.Chat == k.Chat }); i >= 0 {
		k.Name, k.Accepted = cmp.Or(k.Name, list[i].Name), k.Accepted || list[i].Accepted
		list = slices.Delete(list, i, i+1)
	}
	newest := func(a, b KnownChat) int {
		return cmp.Or(b.LastSeen.Compare(a.LastSeen), strings.Compare(b.Chat, a.Chat))
	}
	list = append(list, k)
	if len(list) > MaxChatsKept {
		// Accepted chats stay before the others.
		slices.SortFunc(list, func(a, b KnownChat) int {
			if a.Accepted != b.Accepted {
				if a.Accepted {
					return -1
				}
				return 1
			}
			return newest(a, b)
		})
		list = list[:MaxChatsKept]
	}
	slices.SortFunc(list, newest)
	if s.d.Known == nil {
		s.d.Known = map[string][]KnownChat{}
	}
	s.d.Known[k.Binding] = list
	return s.save()
}

func (s *jsonStore) KnownChats(_ context.Context, binding string) ([]KnownChat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.d.Known[binding]), nil
}

func (s *jsonStore) Senders(_ context.Context, binding string, limit int) ([]Sender, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append([]Sender(nil), s.d.Senders[binding]...)
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

func (s *jsonStore) ChatOf(_ context.Context, binding, senderID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.d.Chats[binding+"\x00"+senderID]
	return id, ok, nil
}

func (s *jsonStore) SetChat(_ context.Context, binding, senderID, chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Chats[binding+"\x00"+senderID] = chatID
	return s.save()
}

func (s *jsonStore) ClearChat(_ context.Context, binding, senderID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := binding + "\x00" + senderID
	if _, ok := s.d.Chats[k]; !ok {
		return nil
	}
	delete(s.d.Chats, k)
	return s.save()
}

func (s *jsonStore) EnsureKey(_ context.Context, generate func() ([]byte, error)) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		return append([]byte(nil), s.key...), nil
	}
	if s.keyPath != "" {
		_, err := os.Stat(s.keyPath)
		switch {
		case err == nil:
			// On Windows a key file written before LocalAI set access
			// control lists is made private instead of refused.
			restricted, err := fsperm.CheckOrRestrict(s.keyPath)
			if err != nil {
				return nil, fmt.Errorf("connectors: the key file: %w", err)
			}
			if restricted {
				xlog.Warn("Other users could open the connectors key file; it is now private", "path", s.keyPath)
			}
			k, err := os.ReadFile(s.keyPath)
			if err != nil || len(k) != KeySize {
				return nil, fmt.Errorf("connectors: the key file is not a 32-byte key (%v)", err)
			}
			s.key = k
			return append([]byte(nil), k...), nil
		case !os.IsNotExist(err):
			return nil, err
		}
	}
	k, err := generate()
	if err != nil {
		return nil, err
	}
	if s.keyPath != "" {
		if err := fsperm.WriteFile(s.keyPath, k, 0o600); err != nil {
			return nil, err
		}
	}
	s.key = k
	return append([]byte(nil), k...), nil
}

func (s *jsonStore) PutPairing(_ context.Context, binding string, p Pairing) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Pairings[binding] = p
	return s.save()
}

func (s *jsonStore) ConsumePairing(_ context.Context, binding, hash string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.d.Pairings[binding]
	if !ok || p.Hash != hash {
		return false, nil
	}
	if !now.Before(p.Expires) {
		return false, nil
	}
	delete(s.d.Pairings, binding)
	if err := s.save(); err != nil {
		s.d.Pairings[binding] = p
		return false, err
	}
	return true, nil
}

func (s *jsonStore) SetCapsIfEmpty(_ context.Context, id string, caps []string) (bool, error) {
	if !s.beginWrite(id, "") {
		return false, ErrRecoveryHeld
	}
	defer s.endWrite()
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.d.Bindings[id]
	if !ok || len(b.Caps) > 0 || len(caps) == 0 {
		return false, nil
	}
	old := b
	b.Caps = append([]string(nil), caps...)
	s.d.Bindings[id] = b
	if err := s.save(); err != nil {
		s.d.Bindings[id] = old
		return false, err
	}
	return true, nil
}

func (s *jsonStore) AddCapIfAbsent(_ context.Context, id, capability string) (bool, error) {
	if !s.beginWrite(id, "") {
		return false, ErrRecoveryHeld
	}
	defer s.endWrite()
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.d.Bindings[id]
	if !ok || len(b.Caps) == 0 || slices.Contains(b.Caps, capability) {
		return false, nil
	}
	old := b
	b.Caps = append(slices.Clone(b.Caps), capability)
	s.d.Bindings[id] = b
	if err := s.save(); err != nil {
		s.d.Bindings[id] = old
		return false, err
	}
	return true, nil
}

func (s *jsonStore) SetAccountID(_ context.Context, id, accountID string) error {
	if !s.beginWrite(id, "") {
		return ErrRecoveryHeld
	}
	defer s.endWrite()
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.d.Bindings[id]
	if !ok || b.AccountID == accountID {
		return nil
	}
	old := b
	b.AccountID = accountID
	s.d.Bindings[id] = b
	if err := s.save(); err != nil {
		s.d.Bindings[id] = old
		return err
	}
	return nil
}

func (s *jsonStore) ClaimMigration(_ context.Context, name string, now time.Time, lease time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.d.Migrations[name]
	if had && (old.Done || now.Sub(old.Started) < lease) {
		return false, nil
	}
	s.d.Migrations[name] = migrationRecord{Started: now.UTC()}
	if err := s.save(); err != nil {
		if had {
			s.d.Migrations[name] = old
		} else {
			delete(s.d.Migrations, name)
		}
		return false, err
	}
	return true, nil
}

func (s *jsonStore) FinishMigration(_ context.Context, name string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.d.Migrations[name]
	r.Done, r.Finished = true, now.UTC()
	s.d.Migrations[name] = r
	return s.save()
}

func (s *jsonStore) ReleaseMigration(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.d.Migrations[name]
	if !ok || r.Done {
		return nil
	}
	delete(s.d.Migrations, name)
	return s.save()
}
