package studio

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// requesterName is the name of a sender as an add-on may show it.
func requesterName(name, username string) string {
	n := cmp.Or(strings.TrimSpace(name), strings.TrimSpace(username))
	n = strings.Join(strings.FieldsFunc(n, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }), " ")
	if r := []rune(n); len(r) > maxPlaceNameRunes {
		n = string(r[:maxPlaceNameRunes])
	}
	return n
}

// requesterOf says who asks for what the running turn of rec does, as an
// add-on is told. It is read at each call, so a sender who joins a running
// turn counts from then on. The second result is false for a chat that takes
// no messages of a chat platform.
func (s *Service) requesterOf(ctx context.Context, rec session.ChatRecord) (contract.Requester, bool) {
	owner, other := contract.Requester{Owner: true}, contract.Requester{}
	if g, ok := s.access.get(rec.ID); ok {
		switch {
		case g.Others:
			other.Name = g.Other
			return other, true
		case g.Typed || g.ByOwner || len(g.Senders) > 0:
			return owner, true
		}
	} else if by := s.access.standingOf(rec.ID); by != nil {
		// Work that somebody set up earlier.
		return s.standingRequester(ctx, by), true
	}
	if r, ok := s.triggerRequester(ctx, rec); ok {
		return r, true
	}
	// A turn of a messaging chat, or of a sub-agent of one, that nothing tells
	// about.
	return other, s.viaConnector(ctx, rec)
}

func (s *Service) standingRequester(ctx context.Context, by *session.SetBy) contract.Requester {
	if by.Typed && len(by.Senders) == 0 {
		return contract.Requester{Owner: true}
	}
	c := s.connectors
	if c == nil || c.o.Store == nil || len(by.Senders) == 0 {
		return contract.Requester{}
	}
	b, err := c.o.Store.GetBinding(ctx, by.Binding)
	if err != nil {
		return contract.Requester{}
	}
	for _, w := range by.Senders {
		if !ownerAccount(b, w.ID, w.Chat, w.Direct, c.o.Clock()) {
			return contract.Requester{Name: requesterName("", w.Username)}
		}
	}
	return contract.Requester{Owner: true}
}

// ownersWork says whether every message is the owner's: typed by them, or the
// report of work that they set up with typed words.
func ownersWork(taken []store.Pending) bool {
	return !slices.ContainsFunc(taken, func(t store.Pending) bool {
		return !t.Typed && (t.Sender != nil || t.SetBy == nil || !t.SetBy.Typed || len(t.SetBy.Senders) > 0)
	})
}
