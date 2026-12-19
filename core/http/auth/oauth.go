package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"
	"golang.org/x/oauth2"
	githubOAuth "golang.org/x/oauth2/github"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/randtoken"
)

// oidcSupportedSigningAlgs is the set of ID-token signature algorithms the OIDC
// verifier accepts. go-oidc defaults to RS256 only, which rejects identity
// providers that sign tokens with EC keys (ES*) or other algorithms — e.g.
// Authentik configured with an EC signing key fails the callback with
// "unexpected signature algorithm ... expected [RS256]" (#10677). All entries
// are asymmetric algorithms verified against the provider's published JWKS;
// HS256 is intentionally excluded (it is symmetric and would validate against
// the client secret, a different and security-sensitive trust model).
var oidcSupportedSigningAlgs = []string{
	oidc.RS256, oidc.RS384, oidc.RS512,
	oidc.ES256, oidc.ES384, oidc.ES512,
	oidc.PS256, oidc.PS384, oidc.PS512,
	oidc.EdDSA,
}

// OIDCSupportedSigningAlgs returns a copy of the ID-token signature algorithms
// the OIDC verifier accepts. Exposed for tests.
func OIDCSupportedSigningAlgs() []string {
	return append([]string(nil), oidcSupportedSigningAlgs...)
}

// providerEntry holds the OAuth2/OIDC config for a single provider.
type providerEntry struct {
	oauth2Config oauth2.Config
	oidcVerifier *oidc.IDTokenVerifier // nil for GitHub (API-based user info)
	name         string
	apiURL       string // GitHub only: base URL of the REST API
	// allowedOrgs is GitHub only: lower-case org logins. When not empty, a
	// sign-in needs an active membership of at least one of them.
	allowedOrgs []string
	// groupsClaim is OIDC only: claim name for groups; empty = don't read groups.
	groupsClaim string
}

// oauthUserInfo is a provider-agnostic representation of an authenticated user.
// EmailVerified MUST reflect upstream verification: AssignRole compares Email
// against the configured admin email, so an unverified claim of a privileged
// address must not be honoured. Callers that cannot prove verification set
// EmailVerified=false.
type oauthUserInfo struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	AvatarURL     string
	Groups        []string
}

// OAuthManager manages multiple OAuth/OIDC providers.
type OAuthManager struct {
	providers map[string]*providerEntry
	// localAuth and linkVerifiedEmail decide what a first OAuth/OIDC sign-in
	// does when a local account has the same email; see localAccountDecision.
	localAuth         bool
	linkVerifiedEmail bool
}

// OAuthParams groups the parameters needed to create an OAuthManager.
type OAuthParams struct {
	GitHubClientID     string
	GitHubClientSecret string
	OIDCIssuer         string
	OIDCClientID       string
	OIDCClientSecret   string
	// LocalAuth is true when local email and password sign-in is enabled.
	// A first OAuth/OIDC sign-in with the email of a local account is then
	// refused, or linked to it when LinkVerifiedEmail allows.
	LocalAuth bool
	// LinkVerifiedEmail lets a first OAuth/OIDC sign-in whose email the
	// provider verified sign in to the local account with that email,
	// instead of being refused. Off by default.
	LinkVerifiedEmail bool
	// GitHubAllowedOrgs limits GitHub sign-in to active members of at least
	// one of these orgs (case-insensitive). Empty means no limit. When set,
	// the read:org scope is requested.
	GitHubAllowedOrgs []string
	// OIDCGroupsClaim is the ID-token claim carrying group names (default "groups").
	OIDCGroupsClaim string
}

// NewOAuthManager creates an OAuthManager from the given params.
func NewOAuthManager(baseURL string, params OAuthParams) (*OAuthManager, error) {
	m := &OAuthManager{providers: make(map[string]*providerEntry), localAuth: params.LocalAuth, linkVerifiedEmail: params.LinkVerifiedEmail}

	if params.GitHubClientID != "" {
		allowedOrgs := normalizeGitHubOrgs(params.GitHubAllowedOrgs)
		scopes := []string{"user:email", "read:user"}
		if len(allowedOrgs) > 0 {
			scopes = append(scopes, githubOrgScope)
		}
		m.providers[ProviderGitHub] = &providerEntry{
			name: ProviderGitHub,
			oauth2Config: oauth2.Config{
				ClientID:     params.GitHubClientID,
				ClientSecret: params.GitHubClientSecret,
				Endpoint:     githubOAuth.Endpoint,
				RedirectURL:  baseURL + "/api/auth/github/callback",
				Scopes:       scopes,
			},
			apiURL:      defaultGitHubAPIURL,
			allowedOrgs: allowedOrgs,
		}
	}

	if params.OIDCClientID != "" && params.OIDCIssuer != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		provider, err := oidc.NewProvider(ctx, params.OIDCIssuer)
		if err != nil {
			return nil, fmt.Errorf("OIDC discovery failed for %s: %w", params.OIDCIssuer, err)
		}

		verifier := provider.Verifier(&oidc.Config{
			ClientID:             params.OIDCClientID,
			SupportedSigningAlgs: oidcSupportedSigningAlgs,
		})

		groupsClaim := params.OIDCGroupsClaim
		if groupsClaim == "" {
			groupsClaim = "groups"
		}
		m.providers[ProviderOIDC] = &providerEntry{
			name: ProviderOIDC,
			oauth2Config: oauth2.Config{
				ClientID:     params.OIDCClientID,
				ClientSecret: params.OIDCClientSecret,
				Endpoint:     provider.Endpoint(),
				RedirectURL:  baseURL + "/api/auth/oidc/callback",
				Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
			},
			oidcVerifier: verifier,
			groupsClaim:  groupsClaim,
		}
	}

	return m, nil
}

// Providers returns the list of configured provider names.
func (m *OAuthManager) Providers() []string {
	names := make([]string, 0, len(m.providers))
	for name := range m.providers {
		names = append(names, name)
	}
	return names
}

// LoginHandler redirects the user to the OAuth provider's login page.
func (m *OAuthManager) LoginHandler(providerName string) echo.HandlerFunc {
	return func(c echo.Context) error {
		provider, ok := m.providers[providerName]
		if !ok {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "unknown provider"})
		}

		state, err := randtoken.Hex(16)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to generate state"})
		}

		secure := isSecure(c)
		c.SetCookie(&http.Cookie{
			Name:     "oauth_state",
			Value:    state,
			Path:     "/",
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   600, // 10 minutes
		})

		// Store invite code in cookie if provided
		if inviteCode := c.QueryParam("invite_code"); inviteCode != "" {
			c.SetCookie(&http.Cookie{
				Name:     "invite_code",
				Value:    inviteCode,
				Path:     "/",
				HttpOnly: true,
				Secure:   secure,
				SameSite: http.SameSiteLaxMode,
				MaxAge:   600,
			})
		}

		url := provider.oauth2Config.AuthCodeURL(state)
		return c.Redirect(http.StatusTemporaryRedirect, url)
	}
}

// CallbackHandler handles the OAuth callback, creates/updates the user, and
// creates a session.
func (m *OAuthManager) CallbackHandler(providerName string, db *gorm.DB, adminEmail, registrationMode, hmacSecret string) echo.HandlerFunc {
	return func(c echo.Context) error {
		provider, ok := m.providers[providerName]
		if !ok {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "unknown provider"})
		}

		// Validate state
		stateCookie, err := c.Cookie("oauth_state")
		if err != nil || stateCookie.Value == "" || subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(c.QueryParam("state"))) != 1 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid OAuth state"})
		}

		// Clear state cookie
		c.SetCookie(&http.Cookie{
			Name:     "oauth_state",
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecure(c),
			MaxAge:   -1,
		})

		// Exchange code for token
		code := c.QueryParam("code")
		if code == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "missing authorization code"})
		}

		ctx, cancel := context.WithTimeout(c.Request().Context(), 30*time.Second)
		defer cancel()

		token, err := provider.oauth2Config.Exchange(ctx, code)
		if err != nil {
			xlog.Error("OAuth code exchange failed", "provider", providerName, "error", err)
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "OAuth authentication failed"})
		}

		// Fetch user info — branch based on provider type
		var userInfo *oauthUserInfo
		if provider.oidcVerifier != nil {
			userInfo, err = extractOIDCUserInfo(ctx, provider.oidcVerifier, token, provider.groupsClaim)
		} else {
			userInfo, err = fetchGitHubUserInfoAsOAuth(ctx, provider.apiURL, token.AccessToken)
		}
		if err != nil {
			// Surface the real cause server-side: ID-token verify failures (issuer/
			// audience mismatch behind a reverse proxy), a missing id_token, claim
			// parse errors, or the GitHub userinfo HTTP status/body. The client still
			// gets the generic message below; details go to logs only. See #10677.
			xlog.Error("OAuth callback: failed to resolve user info", "provider", providerName, "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to fetch user info"})
		}

		// The org limit is checked at every sign-in, before an account is
		// created, linked or signed in to: someone who left the org cannot
		// sign in again, and the first account (the admin) must pass too.
		if len(provider.allowedOrgs) > 0 {
			if err := checkGitHubOrgMembership(ctx, provider.apiURL, token.AccessToken, provider.allowedOrgs); err != nil {
				if errors.Is(err, errGitHubNotMember) {
					xlog.Info("GitHub sign-in refused: not an active member of an allowed org", "subject", userInfo.Subject, "detail", err)
					return c.Redirect(http.StatusTemporaryRedirect, "/login?error="+ErrGitHubOrgRequired)
				}
				xlog.Error("GitHub sign-in refused: org membership check failed", "subject", userInfo.Subject, "error", err)
				return c.Redirect(http.StatusTemporaryRedirect, "/login?error="+ErrGitHubOrgCheckFailed)
			}
		}

		// Retrieve invite code from cookie if present
		var inviteCode string
		if ic, err := c.Cookie("invite_code"); err == nil && ic.Value != "" {
			inviteCode = ic.Value
			// Clear the invite code cookie
			c.SetCookie(&http.Cookie{
				Name:     "invite_code",
				Value:    "",
				Path:     "/",
				HttpOnly: true,
				Secure:   isSecure(c),
				MaxAge:   -1,
			})
		}

		// Check if user already exists
		var existingUser User
		userExists := db.Where("provider = ? AND subject = ?", providerName, userInfo.Subject).First(&existingUser).Error == nil

		var user *User
		if !userExists {
			// One email must not silently become two accounts: a first
			// sign-in with the email of a local account signs in to it only
			// when the operator allowed it and the provider verified the
			// email; otherwise it is refused.
			local, decision := localAccountDecision(db, userInfo.Email, userInfo.EmailVerified, m.localAuth, m.linkVerifiedEmail)
			switch decision {
			case localAccountRefuse:
				xlog.Info("OAuth sign-in refused: a local account has this email", "provider", providerName)
				return c.Redirect(http.StatusTemporaryRedirect, "/login?error="+ErrLocalAccountExists)
			case localAccountLink:
				xlog.Info("OAuth sign-in linked to the local account with the verified email", "provider", providerName, "user", local.ID)
				user = local
			}
		}
		// A linked local account (user set above) keeps its provider,
		// password and profile as they are.
		if user == nil && userExists {
			// Existing user — update profile fields, no invite gating needed
			existingUser.Name = userInfo.Name
			existingUser.AvatarURL = userInfo.AvatarURL
			if userInfo.Email != "" {
				existingUser.Email = strings.ToLower(strings.TrimSpace(userInfo.Email))
			}
			if provider.oidcVerifier != nil {
				existingUser.Groups = GroupList(userInfo.Groups)
			}
			db.Save(&existingUser)
			user = &existingUser
		} else if user == nil {
			// New user — validate invite BEFORE creating, inside a transaction
			var validInvite *InviteCode
			txErr := WithUserSeats(db, func(tx *gorm.DB) error {
				// Refuse a first sign-in when the user limit is reached.
				if err := LockUserSeats(tx); err != nil {
					return err
				}
				if err := CheckUserSeat(tx); err != nil {
					return err
				}
				email := ""
				if userInfo.Email != "" {
					email = strings.ToLower(strings.TrimSpace(userInfo.Email))
				}

				// roleEmail is what AssignRole and NeedsInviteOrApproval
				// use to short-circuit on admin-email matches. Pass the
				// unverified-email-substituted form so an IdP-supplied
				// copy of LOCALAI_ADMIN_EMAIL doesn't bypass either gate.
				roleEmail := emailForRoleDecision(email, userInfo.EmailVerified)
				role := AssignRole(tx, roleEmail, adminEmail)
				status := StatusActive

				if NeedsInviteOrApproval(tx, roleEmail, adminEmail, registrationMode) {
					if registrationMode == "invite" {
						if inviteCode == "" {
							return fmt.Errorf("invite_required")
						}
						invite, err := ValidateInvite(tx, inviteCode, hmacSecret)
						if err != nil {
							return fmt.Errorf("invalid_invite")
						}
						validInvite = invite
						status = StatusActive
					} else {
						// approval mode — create as pending
						status = StatusPending
					}
				}

				newUser := User{
					ID:        uuid.New().String(),
					Email:     email,
					Name:      userInfo.Name,
					AvatarURL: userInfo.AvatarURL,
					Provider:  providerName,
					Subject:   userInfo.Subject,
					Role:      role,
					Status:    status,
					Groups:    GroupList(userInfo.Groups),
				}
				if err := tx.Create(&newUser).Error; err != nil {
					return fmt.Errorf("failed to create user: %w", err)
				}

				if validInvite != nil {
					ConsumeInvite(tx, validInvite, newUser.ID)
				}

				user = &newUser
				return nil
			})

			if txErr != nil {
				if errors.Is(txErr, ErrUserLimit) {
					return c.Redirect(http.StatusTemporaryRedirect, "/login?error=user_limit_reached")
				}
				msg := txErr.Error()
				if msg == "invite_required" {
					return c.Redirect(http.StatusTemporaryRedirect, "/login?error=invite_required")
				}
				if msg == "invalid_invite" {
					return c.Redirect(http.StatusTemporaryRedirect, "/login?error=invalid_invite")
				}
				return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create user"})
			}
		}

		if user.Status != StatusActive {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "account pending approval"})
		}

		// Same gate as roleEmail above: only verified emails can flip an
		// existing user to admin via the LOCALAI_ADMIN_EMAIL match.
		if userInfo.EmailVerified {
			MaybePromote(db, user, adminEmail)
		}

		// Create session
		sessionID, err := CreateSession(db, user.ID, hmacSecret)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		}

		SetSessionCookie(c, sessionID)
		return c.Redirect(http.StatusTemporaryRedirect, "/app")
	}
}

// extractOIDCUserInfo extracts user info from the OIDC ID token.
func extractOIDCUserInfo(ctx context.Context, verifier *oidc.IDTokenVerifier, token *oauth2.Token, groupsClaim string) (*oauthUserInfo, error) {
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return nil, fmt.Errorf("no id_token in token response")
	}

	idToken, err := verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("failed to verify ID token: %w", err)
	}

	var claims struct {
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified *bool  `json:"email_verified"`
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("failed to parse ID token claims: %w", err)
	}

	// Default to false on absence: an IdP that doesn't issue the claim is
	// not asserting verification, and we must not promote on its email.
	verified := claims.EmailVerified != nil && *claims.EmailVerified

	info := &oauthUserInfo{
		Subject:       claims.Sub,
		Email:         claims.Email,
		EmailVerified: verified,
		Name:          claims.Name,
		AvatarURL:     claims.Picture,
	}
	if groupsClaim != "" {
		var raw map[string]any
		if err := idToken.Claims(&raw); err == nil {
			info.Groups = normalizeOIDCGroups(raw[groupsClaim])
		}
	}
	return info, nil
}

func normalizeOIDCGroups(v any) []string {
	var items []string
	switch g := v.(type) {
	case []string:
		items = g
	case []any:
		for _, it := range g {
			if s, ok := it.(string); ok {
				items = append(items, s)
			}
		}
	case string:
		if g != "" {
			items = []string{g}
		}
	default:
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, it := range items {
		// Group names are canonicalised to lower case so a claim value and a
		// project manifest entry written by a person compare equal regardless
		// of casing.
		it = strings.ToLower(strings.TrimSpace(it))
		if it == "" || seen[it] {
			continue
		}
		seen[it] = true
		out = append(out, it)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}

type githubUserInfo struct {
	ID        int    `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
}

type githubEmail struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// fetchGitHubUserInfoAsOAuth fetches GitHub user info and returns it as oauthUserInfo.
// GitHub only surfaces verified emails (public profile email and the
// /user/emails Verified=true filter), so a non-empty email is always verified.
func fetchGitHubUserInfoAsOAuth(ctx context.Context, apiURL, accessToken string) (*oauthUserInfo, error) {
	info, err := fetchGitHubUserInfo(ctx, apiURL, accessToken)
	if err != nil {
		return nil, err
	}
	return &oauthUserInfo{
		Subject:       fmt.Sprintf("%d", info.ID),
		Email:         info.Email,
		EmailVerified: info.Email != "",
		Name:          info.Name,
		AvatarURL:     info.AvatarURL,
	}, nil
}

func fetchGitHubUserInfo(ctx context.Context, apiURL, accessToken string) (*githubUserInfo, error) {
	client := httpclient.NewWithTimeout(10 * time.Second)

	req, _ := http.NewRequestWithContext(ctx, "GET", apiURL+"/user", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var info githubUserInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, err
	}

	// If no public email, fetch from /user/emails
	if info.Email == "" {
		info.Email, _ = fetchGitHubPrimaryEmail(ctx, apiURL, accessToken)
	}

	return &info, nil
}

func fetchGitHubPrimaryEmail(ctx context.Context, apiURL, accessToken string) (string, error) {
	client := httpclient.NewWithTimeout(10 * time.Second)

	req, _ := http.NewRequestWithContext(ctx, "GET", apiURL+"/user/emails", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	var emails []githubEmail
	if err := json.Unmarshal(body, &emails); err != nil {
		return "", err
	}

	for _, e := range emails {
		if e.Primary && e.Verified {
			return e.Email, nil
		}
	}

	// Fall back to first verified email
	for _, e := range emails {
		if e.Verified {
			return e.Email, nil
		}
	}

	return "", fmt.Errorf("no verified email found")
}
