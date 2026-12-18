// SPDX-License-Identifier: MIT
package contract

import (
	"context"
	"strings"
	"unicode"
)

// RequesterFeatureLevel is the feature level from which a host sends
// Request.Requester.
const RequesterFeatureLevel uint64 = 42

// MaxRequesterName bounds the name of a requester, in bytes.
const MaxRequesterName = 320

// Requester says who asked for a call made in a chat where people other than
// the owner can write, such as a chat of a messaging app.
type Requester struct {
	// Owner says that every person whose message is part of the turn is the
	// owner. An add-on treats false as somebody else: it records what is said
	// under Name, keeps nothing as the owner's preference, and refuses what
	// only the owner may do.
	Owner bool `json:"owner"`
	// Name is what the platform calls the first of the others, for reading
	// only. It is not an identity, and it may be empty.
	Name string `json:"name,omitempty"`
}

// ValidRequester says whether r can be sent. Nil is valid.
func ValidRequester(r *Requester) bool {
	return r == nil || len(r.Name) <= MaxRequesterName && strings.IndexFunc(r.Name, unicode.IsControl) < 0
}

type requesterKey struct{}

// WithRequester returns a context that carries who asked for the calls made
// with it. Only host code sets it.
func WithRequester(ctx context.Context, r Requester) context.Context {
	return context.WithValue(ctx, requesterKey{}, r)
}

// RequesterFrom returns who asked, when the context says.
func RequesterFrom(ctx context.Context) (Requester, bool) {
	r, ok := ctx.Value(requesterKey{}).(Requester)
	return r, ok
}
