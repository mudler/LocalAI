package auth

import (
	"strings"

	"gorm.io/gorm"
)

// emailForRoleDecision returns the email value to use for role assignment
// (admin promotion, admin-email invite bypass) when handling an OAuth/OIDC
// callback. An unverified email must NOT be honoured for these checks —
// otherwise an attacker who can register on the configured IdP with an
// unverified copy of LOCALAI_ADMIN_EMAIL would inherit admin role on first
// login (via AssignRole) or on every subsequent login (via MaybePromote).
//
// Profile/display uses of the email are unaffected: those happen elsewhere
// in the callback and treat the email as user-supplied advisory data.
func emailForRoleDecision(email string, verified bool) string {
	if !verified {
		return ""
	}
	return email
}

// ErrLocalAccountExists is the error code of the login page when an OAuth or
// OIDC sign-in was refused because a local account has the same email.
const ErrLocalAccountExists = "local_account_exists"

type localAccountOutcome int

const (
	// localAccountNone: no local account has the email; the sign-in creates
	// its own account as before.
	localAccountNone localAccountOutcome = iota
	// localAccountRefuse: a local account has the email and linking is not
	// allowed; the sign-in is refused.
	localAccountRefuse
	// localAccountLink: the sign-in signs in to the local account.
	localAccountLink
)

// localAccountDecision decides a first OAuth/OIDC sign-in (no account has its
// provider and subject yet) when a local account may have the same email.
//
// An account is keyed by provider and subject, so before this check the
// sign-in made a second account for the same person, with its own keys,
// usage and data. A silent link is not safe either: the provider's word on
// the email is only as good as its verification. So the sign-in is refused,
// and the person signs in with the password. An operator who trusts the
// provider can allow linkVerified: a sign-in whose email the provider
// verified then signs in to the local account, and the local account keeps
// its provider and password.
//
// With local sign-in disabled the local account cannot be used, so nothing
// changes: the sign-in gets its own account as before.
func localAccountDecision(db *gorm.DB, email string, verified, localAuth, linkVerified bool) (*User, localAccountOutcome) {
	email = strings.ToLower(strings.TrimSpace(email))
	if !localAuth || email == "" {
		return nil, localAccountNone
	}
	var local User
	if err := db.Where("LOWER(email) = ? AND provider = ?", email, ProviderLocal).First(&local).Error; err != nil {
		return nil, localAccountNone
	}
	if linkVerified && verified {
		return &local, localAccountLink
	}
	return nil, localAccountRefuse
}
