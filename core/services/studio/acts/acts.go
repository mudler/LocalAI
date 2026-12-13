// Package acts is the state of the approve cards of a chat's actions: the
// requests that the action policy refused while a person watched, and the
// grants that the person's answers made. It lives with the chat record, never
// in the workspace, so the code a tool runs cannot change it.
//
// A request holds a redacted summary of the call and its ArgsHash, never the
// content of the arguments.
package acts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The states of a request.
const (
	StatePending   = "pending"
	StateOnce      = "once"
	StateRun       = "run"
	StatePermanent = "permanent"
	StateDenied    = "denied"
	StateExpired   = "expired"
	// StateRefused is a request whose grant the ceiling does not admit any
	// more: it stays so, and every later answer gets the same reason.
	StateRefused = "refused"
)

// Limits of the state of one chat.
const (
	MaxPending  = 3
	MaxRequests = 50
	MaxGrants   = 50
	// OnceTTL is how long a one-use grant waits for the call it was made for.
	OnceTTL = 10 * time.Minute
	// UnattendedTTL is how long a request of a run nobody watched stays open.
	UnattendedTTL = 24 * time.Hour
	// MaxSummary caps the redacted summary of a call.
	MaxSummary = 240
)

// Request is a call that the policy refused and a person may approve.
type Request struct {
	ID       string `json:"id"`
	ChatID   string `json:"chat_id"`
	Owner    string `json:"owner"`
	Tool     string `json:"tool"`
	ArgsHash string `json:"args_hash"`
	// Summary is the redacted summary of the arguments (see Summarize).
	Summary string `json:"summary,omitempty"`
	// Missing are the grants the run lacked.
	Missing []string `json:"missing"`
	// Origin is the origin of the chat (see session.Origin*); empty for a chat
	// the person started.
	Origin string `json:"origin,omitempty"`
	// OriginID names the trigger or the task of the run that asked (see
	// session.ChatRecord.OriginID); empty for a chat the person started.
	OriginID string `json:"origin_id,omitempty"`
	// Text is the sentence of the card. The host builds it, never the model.
	Text       string    `json:"text"`
	State      string    `json:"state"`
	Turn       string    `json:"turn,omitempty"`
	AskedAt    time.Time `json:"asked_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	AnsweredAt time.Time `json:"answered_at,omitempty"`
	AnsweredBy string    `json:"answered_by,omitempty"`
	// ReproposedAt is when the host offered the call of a run that ended again
	// (see Service.ActRepropose). It is set once, in the same atomic step that
	// checks it, so a request is proposed again at most once.
	ReproposedAt time.Time `json:"reproposed_at,omitempty"`
}

// Unattended says whether the request comes from a run nobody watched.
func (r Request) Unattended() bool { return r.Origin != "" }

// ProposalKey is the idempotency key of the run that proposes r again: the same
// for every attempt, so a second attempt claims nothing. It names the request
// and the hash of the call, never its content.
func (r Request) ProposalKey() string { return "act-" + r.ID + "-" + r.ArgsHash }

// SameGrant says whether r asks the same tool for the same grants as another
// request, whatever the arguments: the unit that a run keeps only once.
func (r Request) SameGrant(tool string, missing []string) bool {
	if r.Tool != tool || len(r.Missing) != len(missing) {
		return false
	}
	a, b := slices.Clone(r.Missing), slices.Clone(missing)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// Waiting says whether the host may still do something for r at now: a pending
// request of a run nobody watched that did not run out, or a permanent one
// that has not been proposed again.
func (r Request) Waiting(now time.Time) bool {
	if !r.Unattended() {
		return false
	}
	switch r.State {
	case StatePending:
		return r.ExpiresAt.After(now)
	case StatePermanent:
		return r.ReproposedAt.IsZero()
	}
	return false
}

// Grant is the one-use permission that a once answer makes. It is bound to the
// chat that holds it, the tool and the hash of the arguments, so it cannot
// serve another call.
type Grant struct {
	RequestID string    `json:"request_id"`
	Tool      string    `json:"tool"`
	ArgsHash  string    `json:"args_hash"`
	Missing   []string  `json:"missing"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ChatState is what a chat keeps of its approve cards.
type ChatState struct {
	Requests []Request `json:"requests,omitempty"`
	Once     []Grant   `json:"once,omitempty"`
	// Run are the act.* grants that the person gave for this chat only. They
	// widen what the chat holds; they never reach the agent's profile.
	Run []string `json:"run,omitempty"`
}

// Clone returns a deep copy of s.
func (s ChatState) Clone() ChatState {
	s.Requests = slices.Clone(s.Requests)
	for i := range s.Requests {
		s.Requests[i].Missing = slices.Clone(s.Requests[i].Missing)
	}
	s.Once = slices.Clone(s.Once)
	for i := range s.Once {
		s.Once[i].Missing = slices.Clone(s.Once[i].Missing)
	}
	s.Run = slices.Clone(s.Run)
	return s
}

// Empty says whether s holds nothing.
func (s ChatState) Empty() bool {
	return len(s.Requests) == 0 && len(s.Once) == 0 && len(s.Run) == 0
}

// Request returns the request with an ID.
func (s ChatState) Request(id string) (Request, bool) {
	for _, r := range s.Requests {
		if r.ID == id {
			return r, true
		}
	}
	return Request{}, false
}

// Pending returns the requests that wait for an answer.
func (s ChatState) Pending() []Request {
	var out []Request
	for _, r := range s.Requests {
		if r.State == StatePending {
			out = append(out, r)
		}
	}
	return out
}

// PutRequest stores r, replacing the request with the same ID. Past
// MaxRequests the oldest answered requests are dropped.
func (s *ChatState) PutRequest(r Request) {
	replaced := false
	for i := range s.Requests {
		if s.Requests[i].ID == r.ID {
			s.Requests[i] = r
			replaced = true
		}
	}
	if !replaced {
		s.Requests = append(s.Requests, r)
	}
	for len(s.Requests) > MaxRequests {
		drop := -1
		for i, x := range s.Requests {
			if x.State != StatePending {
				drop = i
				break
			}
		}
		if drop < 0 {
			break
		}
		s.Requests = append(s.Requests[:drop], s.Requests[drop+1:]...)
	}
}

// AddGrant stores a one-use grant and drops the ones that ran out. The oldest
// go first when the list is full.
func (s *ChatState) AddGrant(g Grant, now time.Time) {
	out := s.Once[:0:0]
	for _, x := range s.Once {
		if x.ExpiresAt.After(now) && x.RequestID != g.RequestID {
			out = append(out, x)
		}
	}
	out = append(out, g)
	if len(out) > MaxGrants {
		out = out[len(out)-MaxGrants:]
	}
	s.Once = out
}

// Live returns the one-use grants that have not run out.
func (s ChatState) Live(now time.Time) []Grant {
	var out []Grant
	for _, g := range s.Once {
		if g.ExpiresAt.After(now) {
			out = append(out, g)
		}
	}
	return out
}

// Take removes the grant of a request and says whether it was there and live.
// It is the one place a grant is used up: the caller runs it inside the
// store's atomic update, so two calls cannot take the same grant.
func (s *ChatState) Take(requestID string, now time.Time) (Grant, bool) {
	for i, g := range s.Once {
		if g.RequestID != requestID {
			continue
		}
		s.Once = slices.Delete(slices.Clone(s.Once), i, i+1)
		if !g.ExpiresAt.After(now) {
			return Grant{}, false
		}
		return g, true
	}
	return Grant{}, false
}

// AddRun adds act.* names to the grants of the chat's run.
func (s *ChatState) AddRun(names ...string) {
	for _, n := range names {
		if !slices.Contains(s.Run, n) {
			s.Run = append(s.Run, n)
		}
	}
}

// Hash is the ArgsHash of a call: the SHA-256 of its arguments with the keys
// in order, so the same call hashes the same whatever the spacing. Arguments
// that are not JSON hash as they are.
func Hash(args json.RawMessage) string {
	var v any
	canon := []byte(args)
	if err := json.Unmarshal(args, &v); err == nil {
		if b, err := json.Marshal(v); err == nil {
			canon = b
		}
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:16])
}

// shown are the arguments whose value a card may show, cut short. Every other
// argument shows only its size, so the card never carries a file's content, a
// message body or a secret.
var shown = map[string]bool{"path": true, "from": true, "to": true, "name": true, "url": true, "action": true, "command": true, "channel": true, "recipient": true}

const maxShown = 80

// Summarize is the redacted summary of a call's arguments, for a card.
func Summarize(args json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil || len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		s, isStr := m[k].(string)
		switch {
		case isStr && shown[k] && !secretLike(s):
			if r := []rune(s); len(r) > maxShown {
				s = string(r[:maxShown]) + "…"
			}
			parts = append(parts, k+"="+strconv.Quote(s))
		case isStr:
			parts = append(parts, k+"=<"+strconv.Itoa(len([]rune(s)))+" chars>")
		default:
			parts = append(parts, k+"=<"+kindOf(m[k])+">")
		}
	}
	out := strings.Join(parts, ", ")
	if r := []rune(out); len(r) > MaxSummary {
		out = string(r[:MaxSummary]) + "…"
	}
	return out
}

// secretLike says whether a value looks like it carries a credential, so even
// a shown argument hides it.
func secretLike(s string) bool {
	l := strings.ToLower(s)
	for _, w := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "authorization", "bearer ", "-----begin"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case []any:
		return "list"
	case map[string]any:
		return "object"
	}
	return "value"
}
