// Package changeorigin tells who asked for an install, a removal or an
// update, from the request that asked.
package changeorigin

import (
	"context"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// legacyAPIKeyUserID is the account the middleware gives a key of the start
// command (core/http/auth). It is nobody's.
const legacyAPIKeyUserID = "legacy-api-key"

// Of returns the origin of a request. The account is empty when the server
// runs without accounts, and for a key of the start command, which belongs to
// nobody.
func Of(c echo.Context) galleryop.Origin {
	o := galleryop.Origin{}
	u := auth.GetUser(c)
	switch auth.GetSource(c) {
	case auth.UsageSourceWeb:
		o.Source = galleryop.SourcePerson
	case auth.UsageSourceAPIKey:
		o.Source = galleryop.SourceAPIKey
	case auth.UsageSourceLegacy:
		return galleryop.Origin{Source: galleryop.SourceAPIKey}
	case auth.UsageSourceChats:
		// A tool of a chat reaches the API in memory, as its user.
		o.Source = galleryop.SourceAssistant
	default:
		if auth.HeaderAuthenticated(c) {
			return galleryop.Origin{Source: galleryop.SourceAPIKey}
		}
		// A server without authentication does not know who it is.
		return galleryop.Origin{Source: galleryop.SourcePerson}
	}
	if u != nil && u.ID != legacyAPIKeyUserID {
		o.UserID = u.ID
	}
	return o
}

// Context is the context of a request that carries its origin.
func Context(c echo.Context) context.Context {
	return galleryop.WithOrigin(c.Request().Context(), Of(c))
}

// OfAddonActor returns the origin of a change the add-on owner did for a.
func OfAddonActor(a contract.Actor) galleryop.Origin {
	o := galleryop.Origin{Source: galleryop.SourcePerson, UserID: a.UserID}
	switch {
	case a.Mode == "system":
		return galleryop.Origin{Source: galleryop.SourceAuto}
	case a.UserID == "":
		return galleryop.Origin{}
	case a.CredentialID == auth.AddonChatsCredential:
		o.Source = galleryop.SourceAssistant
	case strings.HasPrefix(a.CredentialID, "key:"):
		o.Source = galleryop.SourceAPIKey
	case a.UserID == legacyAPIKeyUserID:
		return galleryop.Origin{Source: galleryop.SourceAPIKey}
	case a.Mode == auth.AddonModeLocalOwner:
		o.UserID = ""
	}
	return o
}
