package pages

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A page can ask for the use of models and agents. It does so in the "grants"
// array of page.json: each entry names what the page wants to call and as
// whom the call runs.
//
//	"grants": [
//	  {"kind": "model", "id": "qwen3", "mode": "viewer"},
//	  {"kind": "agent", "id": "helper", "mode": "author",
//	   "limits": {"rate_per_minute": 20, "daily_tokens": 50000}},
//	  {"kind": "chat"}
//	]
//
// A page without "grants" has no access. A grant in mode viewer runs as the
// person who views the page, with their own rights. A grant in mode author
// runs as the page's author, for signed-in viewers, within the limits; it
// works only after the author confirmed it for the version of the page that
// runs (see Grants). The declaration is only a request: it grants nothing.

// The kinds of grant.
const (
	GrantModel = "model"
	GrantAgent = "agent"
	GrantChat  = "chat"
)

// The modes of a grant.
const (
	ModeViewer = "viewer"
	ModeAuthor = "author"
)

// The bounds of a grant.
const (
	// MaxGrants bounds the grants of one page.
	MaxGrants = 16
	// MaxGrantID bounds the id of a model or agent, in bytes.
	MaxGrantID = 200
	// MaxRatePerMinute and MaxDailyTokens bound the limits of an author grant.
	MaxRatePerMinute = 600
	MaxDailyTokens   = 10_000_000
	// DefaultRatePerMinute and DefaultDailyTokens are the limits of an author
	// grant that names none.
	DefaultRatePerMinute = 20
	DefaultDailyTokens   = 50_000
)

// ErrBadGrant means a grant is not valid. The text says why.
var ErrBadGrant = errors.New("pages: this grant is not valid")

// Grant is one entry of the grants of a page.
type Grant struct {
	Kind   string       `json:"kind"` // "model" | "agent" | "chat"
	ID     string       `json:"id,omitempty"`
	Mode   string       `json:"mode"` // "viewer" | "author"
	Limits *GrantLimits `json:"limits,omitempty"`
}

// GrantLimits bound what the viewers of a page may use of an author grant,
// each viewer on their own.
type GrantLimits struct {
	RatePerMinute int `json:"rate_per_minute"`
	DailyTokens   int `json:"daily_tokens"`
}

// ValidGrantKind says whether k is a kind of grant.
func ValidGrantKind(k string) bool { return k == GrantModel || k == GrantAgent || k == GrantChat }

// DefaultLimits are the limits of an author grant that names none.
func DefaultLimits() GrantLimits {
	return GrantLimits{RatePerMinute: DefaultRatePerMinute, DailyTokens: DefaultDailyTokens}
}

// Normalize checks the limits and fills what they leave out (zero) with the
// defaults.
func (l GrantLimits) Normalize() (GrantLimits, error) {
	if l.RatePerMinute < 0 || l.RatePerMinute > MaxRatePerMinute {
		return l, fmt.Errorf("%w: rate_per_minute is 1 to %d", ErrBadGrant, MaxRatePerMinute)
	}
	if l.DailyTokens < 0 || l.DailyTokens > MaxDailyTokens {
		return l, fmt.Errorf("%w: daily_tokens is 1 to %d", ErrBadGrant, MaxDailyTokens)
	}
	if l.RatePerMinute == 0 {
		l.RatePerMinute = DefaultRatePerMinute
	}
	if l.DailyTokens == 0 {
		l.DailyTokens = DefaultDailyTokens
	}
	return l, nil
}

// Normalize checks a grant and returns it in its canonical form: the mode is
// viewer when it is left out, a model or agent has an id and a chat has none,
// limits belong to the author mode only, and an author grant without limits
// gets the defaults.
func (g Grant) Normalize() (Grant, error) {
	g.Kind = strings.TrimSpace(g.Kind)
	g.ID = strings.TrimSpace(g.ID)
	g.Mode = strings.TrimSpace(g.Mode)
	if !ValidGrantKind(g.Kind) {
		return g, fmt.Errorf("%w: kind is model, agent or chat", ErrBadGrant)
	}
	switch {
	case g.Kind == GrantChat && g.ID != "":
		return g, fmt.Errorf("%w: a chat grant has no id", ErrBadGrant)
	case g.Kind != GrantChat && g.ID == "":
		return g, fmt.Errorf("%w: a %s grant needs an id", ErrBadGrant, g.Kind)
	case len(g.ID) > MaxGrantID || !utf8.ValidString(g.ID) || strings.IndexFunc(g.ID, unicode.IsControl) >= 0:
		return g, fmt.Errorf("%w: the id is text of at most %d bytes", ErrBadGrant, MaxGrantID)
	}
	switch g.Mode {
	case "":
		g.Mode = ModeViewer
	case ModeViewer, ModeAuthor:
	default:
		return g, fmt.Errorf("%w: mode is viewer or author", ErrBadGrant)
	}
	switch {
	case g.Mode == ModeAuthor && g.Kind == GrantChat:
		// A message goes to a chat of the viewer: there is no author side to
		// run it as, so the author mode has no meaning for it.
		return g, fmt.Errorf("%w: a chat grant is for the viewer mode only", ErrBadGrant)
	case g.Mode == ModeViewer && g.Limits != nil:
		return g, fmt.Errorf("%w: limits are for the author mode only; a viewer grant uses the viewer's own limits", ErrBadGrant)
	case g.Mode == ModeAuthor:
		l := DefaultLimits()
		if g.Limits != nil {
			var err error
			if l, err = g.Limits.Normalize(); err != nil {
				return g, err
			}
		}
		g.Limits = &l
	}
	return g, nil
}

// Same says whether two grants name the same thing to call.
func (g Grant) Same(o Grant) bool { return g.Kind == o.Kind && g.ID == o.ID }

// ParseGrants reads the "grants" value of page.json strictly, for a page that
// is being written: anything that is not valid is an error that says what to
// fix. An empty value is no grants.
func ParseGrants(raw json.RawMessage) ([]Grant, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if raw[0] != '[' {
		return nil, fmt.Errorf("%w: grants is an array", ErrBadGrant)
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%w: grants is an array of objects", ErrBadGrant)
	}
	if len(list) > MaxGrants {
		return nil, fmt.Errorf("%w: a page has at most %d grants", ErrBadGrant, MaxGrants)
	}
	out := make([]Grant, 0, len(list))
	for i, item := range list {
		var g Grant
		dec := json.NewDecoder(bytes.NewReader(item))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&g); err != nil {
			return nil, fmt.Errorf("%w: grant %d is an object with kind, id, mode and limits only", ErrBadGrant, i+1)
		}
		g, err := g.Normalize()
		if err != nil {
			return nil, fmt.Errorf("grant %d: %w", i+1, err)
		}
		for _, o := range out {
			if o.Same(g) {
				return nil, fmt.Errorf("%w: grant %d repeats %s %q; a page has one grant for each model or agent", ErrBadGrant, i+1, g.Kind, g.ID)
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// grantsOf reads the "grants" value of a page.json that exists already, as the
// listing does: an entry that is not valid, or repeats one before it, is left
// out, so a typo costs the page one grant and not its title. A page reads
// only the grants this returns, so an invalid entry never works.
func grantsOf(raw json.RawMessage) []Grant {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []Grant
	for _, item := range list {
		if len(out) == MaxGrants {
			break
		}
		var g Grant
		dec := json.NewDecoder(bytes.NewReader(item))
		dec.DisallowUnknownFields()
		if dec.Decode(&g) != nil {
			continue
		}
		g, err := g.Normalize()
		if err != nil {
			continue
		}
		dup := false
		for _, o := range out {
			dup = dup || o.Same(g)
		}
		if !dup {
			out = append(out, g)
		}
	}
	return out
}

// FindGrant returns the grant of the list for a kind and id.
func FindGrant(list []Grant, kind, id string) (Grant, bool) {
	for _, g := range list {
		if g.Kind == kind && g.ID == id {
			return g, true
		}
	}
	return Grant{}, false
}
