package session

import "slices"

// SetBy says who set up work that goes on by itself in the chat of a
// messaging app: a loop, a wait or a background sub-agent. Each later run of
// that work checks it again against the settings of the connection, and gets
// the MCP tools and the LocalAI client tools only while these people may still
// use them. It gives no other permission. It is stored with the work, so a
// restart or another frontend reads it. A nil SetBy gives nothing, as for work
// stored before the record existed. Only the host sets it.
type SetBy struct {
	// Typed says the owner of the chat typed the message at the web UI.
	Typed bool `json:"typed,omitempty"`
	// Binding is the connection the senders wrote through.
	Binding string `json:"binding,omitempty"`
	// Senders are the people who asked. The work holds what each of them
	// holds, so the weakest one decides.
	Senders []SetBySender `json:"senders,omitempty"`
}

// SetBySender holds what is needed to ask the connection again what one sender
// may do: the facts of their message that the rules read.
type SetBySender struct {
	ID       string   `json:"id"`
	Username string   `json:"username,omitempty"`
	Chat     string   `json:"chat,omitempty"`
	Thread   string   `json:"thread,omitempty"`
	Direct   bool     `json:"direct,omitempty"`
	Roles    []string `json:"roles,omitempty"`
}

// Equal reports whether o holds the same facts.
func (s SetBySender) Equal(o SetBySender) bool {
	return s.ID == o.ID && s.Username == o.Username && s.Chat == o.Chat && s.Thread == o.Thread &&
		s.Direct == o.Direct && slices.Equal(s.Roles, o.Roles)
}

// Clone returns a copy that is safe to change.
func (b *SetBy) Clone() *SetBy {
	if b == nil {
		return nil
	}
	out := *b
	out.Senders = slices.Clone(b.Senders)
	for i := range out.Senders {
		out.Senders[i].Roles = slices.Clone(out.Senders[i].Roles)
	}
	return &out
}

// WeakestSetBy is the record of work that both a and b had a hand in. It is
// nil when either gives nothing, or when one is typed words of the owner and
// the other a message of a sender: the two are answered in different places.
func WeakestSetBy(a, b *SetBy) *SetBy {
	switch {
	case a == nil || b == nil || a.Typed != b.Typed:
		return nil
	case a.Typed:
		return &SetBy{Typed: true}
	case a.Binding != b.Binding:
		return nil
	}
	out := a.Clone()
	for _, s := range b.Senders {
		if !slices.ContainsFunc(out.Senders, s.Equal) {
			s.Roles = slices.Clone(s.Roles)
			out.Senders = append(out.Senders, s)
		}
	}
	return out
}
