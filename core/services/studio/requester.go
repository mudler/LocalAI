package studio

import (
	"cmp"
	"context"
	"strings"
	"unicode"

	"github.com/mudler/LocalAI/core/services/studio/session"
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
		case g.Typed || len(g.Senders) > 0:
			return owner, true
		}
	} else if by := s.access.standingOf(rec.ID); by != nil {
		// Work that somebody set up earlier.
		return s.standingRequester(ctx, by), true
	}
	// A turn of a messaging chat that nothing tells about.
	return other, rec.Origin == session.OriginConnector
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
