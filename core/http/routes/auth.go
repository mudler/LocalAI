package routes

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// rateLimiter implements a simple per-IP rate limiter for auth endpoints.
type rateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	window   time.Duration
	max      int
}

func newRateLimiter(window time.Duration, max int) *rateLimiter {
	return &rateLimiter{
		attempts: make(map[string][]time.Time),
		window:   window,
		max:      max,
	}
}

func (rl *rateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)

	// Prune old entries
	recent := rl.attempts[key][:0]
	for _, t := range rl.attempts[key] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}

	if len(recent) >= rl.max {
		rl.attempts[key] = recent
		return false
	}

	rl.attempts[key] = append(recent, now)
	return true
}

// cleanup removes stale IP entries that have no recent attempts.
func (rl *rateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := time.Now().Add(-rl.window)
	for ip, attempts := range rl.attempts {
		recent := attempts[:0]
		for _, t := range attempts {
			if t.After(cutoff) {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 {
			delete(rl.attempts, ip)
		} else {
			rl.attempts[ip] = recent
		}
	}
}

func rateLimitMiddleware(rl *rateLimiter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !rl.allow(c.RealIP()) {
				return c.JSON(http.StatusTooManyRequests, map[string]string{
					"error": "too many requests, please try again later",
				})
			}
			return next(c)
		}
	}
}

// parseDuration parses a duration string like "30d", "90d", "1y", "24h".
func parseDuration(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		s = strings.TrimSuffix(s, "d")
		var days int
		for _, c := range s {
			if c < '0' || c > '9' {
				return 0, &time.ParseError{}
			}
			days = days*10 + int(c-'0')
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	if strings.HasSuffix(s, "y") {
		s = strings.TrimSuffix(s, "y")
		var years int
		for _, c := range s {
			if c < '0' || c > '9' {
				return 0, &time.ParseError{}
			}
			years = years*10 + int(c-'0')
		}
		return time.Duration(years) * 365 * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

// revokeAPIKeyHandler deletes a key of the signed-in user. A client key that is
// deleted here is revoked like one deleted on /api/client/keys: onRevoke
// stops the jobs the client started.
func revokeAPIKeyHandler(db *gorm.DB, onRevoke func(ctx context.Context, ownerID, clientID string)) echo.HandlerFunc {
	return func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		keyID := c.Param("id")
		var key auth.UserAPIKey
		isClient := db.Where("id = ? AND user_id = ?", keyID, user.ID).First(&key).Error == nil && key.IsClientKey()
		if err := auth.RevokeAPIKey(db, keyID, user.ID); err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "API key not found"})
		}
		if isClient && onRevoke != nil {
			onRevoke(context.WithoutCancel(c.Request().Context()), user.ID, keyID)
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "API key revoked"})
	}
}

// AddonMeta names an installed add-on in the answer of AdminFeaturesHandler.
type AddonMeta = auth.AddonMeta

// UserLimitHandler answers GET /api/auth/user-limit with the most accounts this
// server allows (max, 0 when there is no limit) and the places in use (used).
// Mount it behind the admin check.
//
// @Summary Show the account limit (admin)
// @Description Returns max, the most accounts the server allows (0 means no limit), and used, the accounts that take a place. Agent workers take none.
// @Tags auth
// @Produce json
// @Success 200 {object} map[string]int
// @Failure 403 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/auth/user-limit [get]
func UserLimitHandler(db *gorm.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		used, err := auth.CountSeatUsers(db)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to count users"})
		}
		return c.JSON(http.StatusOK, map[string]int{"max": auth.UserLimit(), "used": int(used)})
	}
}

// AdminFeaturesHandler lists the features an administrator can grant, with
// the default in force for each one and whether that default is configurable,
// the names of the installed models and the installed add-ons. listAddons
// returns nil when the add-ons cannot be read, which the answer says with
// addons_unavailable. Mount it behind the admin check.
//
// @Summary List the features and their defaults (admin)
// @Description Returns the agent, general and API features with their labels, the default a user gets when their permissions do not name the feature (an administrator's override, or the built-in default), and a configurable flag that tells whether PUT /api/auth/admin/features/{feature}/default accepts the feature. Also returns the names of the installed models, and the installed add-ons as addons (id, title, description). When the installed add-ons cannot be read, addons is empty and addons_unavailable is true.
// @Tags auth
// @Produce json
// @Success 200 {object} map[string]interface{}
// @Failure 403 {object} map[string]interface{}
// @Router /api/auth/admin/features [get]
func AdminFeaturesHandler(db *gorm.DB, listModels func() []string, listAddons auth.ListAddonMetas) echo.HandlerFunc {
	return func(c echo.Context) error {
		modelNames := []string{}
		if listModels != nil {
			if names := listModels(); names != nil {
				modelNames = names
			}
		}
		addons := []AddonMeta{}
		unavailable := false
		if listAddons != nil {
			// A frontend reads them from the add-on owner, as this
			// administrator.
			admin, _ := auth.AddonActor(c)
			if list := listAddons(c.Request().Context(), admin); list != nil {
				addons = list
			} else {
				unavailable = true
			}
		}
		answer := map[string]any{
			"addons":           addons,
			"agent_features":   auth.EffectiveFeatureMetas(db, auth.AgentFeatureMetas()),
			"general_features": auth.EffectiveFeatureMetas(db, auth.GeneralFeatureMetas()),
			"api_features":     auth.EffectiveFeatureMetas(db, auth.APIFeatureMetas()),
			"models":           modelNames,
		}
		if unavailable {
			answer["addons_unavailable"] = true
		}
		return c.JSON(http.StatusOK, answer)
	}
}

// featureDefaultRequest is the body of PUT /api/auth/admin/features/{feature}/default.
type featureDefaultRequest struct {
	Enabled *bool `json:"enabled"`
}

// AdminSetFeatureDefaultHandler changes the default of a feature for every
// user whose permissions do not name it. Only a feature whose metadata is
// marked configurable accepts it. Mount it behind the admin check.
//
// @Summary Change the default of a feature (admin)
// @Description Sets the default of a feature for every user whose permissions do not name it. An explicit value in a user's permissions still wins, and administrators always have every feature. Only features reported as configurable by GET /api/auth/admin/features accept a default; others answer 400. The default is stored in the auth database, so every frontend applies it within 30 seconds.
// @Tags auth
// @Accept json
// @Produce json
// @Param feature path string true "Feature key, for example p2p_pair"
// @Param request body featureDefaultRequest true "The new default"
// @Success 200 {object} auth.FeatureMeta
// @Failure 400 {object} map[string]string
// @Failure 403 {object} map[string]interface{}
// @Failure 404 {object} map[string]string
// @Router /api/auth/admin/features/{feature}/default [put]
func AdminSetFeatureDefaultHandler(db *gorm.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		feature := c.Param("feature")
		var body featureDefaultRequest
		if err := c.Bind(&body); err != nil || body.Enabled == nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "body must be {\"enabled\": true|false}"})
		}
		by := ""
		if u := auth.GetUser(c); u != nil {
			by = u.ID
		}
		err := auth.SetFeatureDefault(db, feature, *body.Enabled, by)
		switch {
		case errors.Is(err, auth.ErrUnknownFeature):
			return c.JSON(http.StatusNotFound, map[string]string{"error": "unknown feature: " + feature})
		case errors.Is(err, auth.ErrFeatureDefaultNotConfigurable):
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "the default of feature " + feature + " is not configurable"})
		case err != nil:
			xlog.Error("Failed to store a feature default", "feature", feature, "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to store the feature default"})
		}
		for _, metas := range [][]auth.FeatureMeta{auth.AgentFeatureMetas(), auth.GeneralFeatureMetas(), auth.APIFeatureMetas()} {
			for _, m := range auth.EffectiveFeatureMetas(db, metas) {
				if m.Key == feature {
					return c.JSON(http.StatusOK, m)
				}
			}
		}
		return c.JSON(http.StatusOK, map[string]any{"key": feature, "default": *body.Enabled, "configurable": true})
	}
}

// AdminUserPermissionsHandler answers GET /api/auth/admin/users/{id}/permissions.
// permissions is the effective map: every feature, with the stored value or
// the default in force. explicit_permissions holds only the stored keys; a
// feature missing from it follows its default.
func AdminUserPermissionsHandler(db *gorm.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		targetID := c.Param("id")
		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}
		explicit, err := auth.GetExplicitPermissions(db, targetID)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read permissions"})
		}
		return c.JSON(http.StatusOK, map[string]any{
			"user_id":              targetID,
			"permissions":          auth.GetPermissionMapForUser(db, &target),
			"explicit_permissions": explicit,
		})
	}
}

// AdminSetUserPermissionsHandler answers PUT /api/auth/admin/users/{id}/permissions.
// The body replaces the stored map. A feature the body does not name, or names
// with null, follows its default.
func AdminSetUserPermissionsHandler(db *gorm.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		targetID := c.Param("id")
		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}

		var body map[string]*bool
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}
		perms := auth.PermissionMap{}
		for k, v := range body {
			if v != nil {
				perms[k] = *v
			}
		}

		if err := auth.UpdateUserPermissions(db, targetID, perms); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update permissions"})
		}

		return c.JSON(http.StatusOK, map[string]any{
			"message":              "permissions updated",
			"user_id":              targetID,
			"permissions":          perms,
			"explicit_permissions": perms,
		})
	}
}

// userAddonsRequest is the body of PUT /api/auth/admin/users/{id}/addons.
// Enabled is a pointer so that a body without it is refused.
type userAddonsRequest struct {
	Enabled *bool    `json:"enabled" validate:"required"`
	Addons  []string `json:"addons,omitempty"`
}

// userAddonsResponse is the answer of PUT /api/auth/admin/users/{id}/addons.
type userAddonsResponse struct {
	Message       string              `json:"message"`
	UserID        string              `json:"user_id"`
	AllowedAddons auth.AddonAllowlist `json:"allowed_addons"`
	// Warning says what of taking the removed add-ons away did not finish:
	// running work that was not stopped, or connectors that were not
	// switched off. The saved access stands and holds from the next call.
	Warning string `json:"warning,omitempty"`
}

// AdminSetUserAddonsHandler replaces the add-ons a user may use. Mount it
// behind the admin check. save saves the change and takes the removed add-ons
// away; nil only saves.
//
// @Summary Choose the add-ons a user may use (admin)
// @Description Replaces the add-on access of a user. enabled is required, and a body without it answers 400. With enabled false the user may use every add-on, the ones installed later too. With enabled true the user may use only the listed add-ons, and an empty list means none. A malformed add-on ID answers 400. Duplicates are dropped and IDs of add-ons that are not installed are kept. Administrators always have every add-on, and the addons feature is still required. The add-ons the change takes away are taken from the user at once: the user's running work on them is stopped and the user's connectors of them are switched off, the shared ones too. They stay off when the access is given back. When that does not finish, the answer is still 200 with a warning, and the saved access holds from the next call.
// @Tags auth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param request body userAddonsRequest true "The add-on access of the user"
// @Success 200 {object} userAddonsResponse
// @Failure 400 {object} map[string]string
// @Failure 403 {object} map[string]interface{}
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/auth/admin/users/{id}/addons [put]
func AdminSetUserAddonsHandler(db *gorm.DB, save auth.SaveAddonAccess) echo.HandlerFunc {
	return func(c echo.Context) error {
		targetID := c.Param("id")
		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update add-on access"})
		}

		var body userAddonsRequest
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}
		allowlist, err := auth.NewAddonAllowlist(body.Enabled, body.Addons)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}

		if save == nil {
			save = func(context.Context, contract.Actor, string, auth.AddonAllowlist) (string, error) {
				_, _, err := auth.UpdateAddonAllowlist(db, targetID, allowlist)
				return "", err
			}
		}
		// The owner checks the administrator again before it stops anything.
		// A caller without a named credential (the legacy API key) still
		// saves, and the revocation then answers with a warning.
		admin, _ := auth.AddonActor(c)
		warning, err := save(c.Request().Context(), admin, targetID, allowlist)
		if err != nil {
			xlog.Error("failed to update add-on access", "user", targetID, "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update add-on access"})
		}

		return c.JSON(http.StatusOK, userAddonsResponse{Message: "add-on access updated", UserID: targetID, AllowedAddons: allowlist, Warning: warning})
	}
}

// AdminListUsersHandler answers GET /api/auth/admin/users. Mount it behind the
// admin check: besides the account it carries two admin-only fields, when the
// person was last active (lastActiveAt, null until they made an authenticated
// request) and how many API keys they hold (apiKeyCount, a number, never the
// keys or their names).
func AdminListUsersHandler(db *gorm.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		var users []auth.User
		if err := db.Order("created_at ASC").Find(&users).Error; err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list users"})
		}

		// Admin-only fields: when a person was last active and how many API
		// keys they hold (a count, never the keys).
		keyCounts, err := auth.CountAPIKeysByUser(db)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list users"})
		}

		result := make([]map[string]any, 0, len(users))
		for _, u := range users {
			entry := map[string]any{
				"id":        u.ID,
				"email":     u.Email,
				"name":      u.Name,
				"avatarUrl": u.AvatarURL,
				"role":      u.Role,
				"status":    u.Status,
				"provider":  u.Provider,
				"createdAt": u.CreatedAt,
				// null until the person makes an authenticated request.
				"lastActiveAt": u.LastActiveAt,
				"apiKeyCount":  keyCounts[u.ID],
			}
			entry["permissions"] = auth.GetPermissionMapForUser(db, &u)
			explicit, err := auth.GetExplicitPermissions(db, u.ID)
			if err != nil {
				return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list users"})
			}
			entry["explicit_permissions"] = explicit
			entry["allowed_models"] = auth.GetModelAllowlist(db, u.ID)
			addons, err := auth.GetAddonAllowlist(db, u.ID)
			if err != nil {
				return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list users"})
			}
			entry["allowed_addons"] = addons
			if quotas, err := auth.GetQuotaStatuses(db, u.ID); err == nil && len(quotas) > 0 {
				entry["quotas"] = quotas
			}
			result = append(result, entry)
		}

		return c.JSON(http.StatusOK, map[string]any{"users": result})
	}
}

// RegisterAuthRoutes registers authentication-related API routes.
// revokeUserP2PDevices revokes the P2P sign-in devices of a user that an
// administrator disabled or deleted. The account change already stands; a
// failure here is logged, and the allowlist reload of every frontend leaves
// those devices out anyway because their owner is not active.
func revokeUserP2PDevices(c echo.Context, app *application.Application, userID, by string) {
	if err := app.RevokeUserDevices(c.Request().Context(), userID, by); err != nil {
		xlog.Warn("Could not revoke the P2P devices of a user", "user", userID, "error", err)
	}
}

func RegisterAuthRoutes(e *echo.Echo, app *application.Application) {
	appConfig := app.ApplicationConfig()
	db := app.AuthDB()

	if db != nil && appConfig.Auth.SMTP.Enabled() && authEmailBaseURL(appConfig) == "" {
		xlog.Warn("SMTP is configured but the external base URL is not set: password reset and invite emails are disabled. Set --external-base-url (LOCALAI_BASE_URL) to enable them")
	}

	// GET /api/auth/status - public, returns auth state
	e.GET("/api/auth/status", func(c echo.Context) error {
		authEnabled := db != nil
		providers := []string{}
		hasUsers := false

		if authEnabled {
			var count int64
			db.Model(&auth.User{}).Count(&count)
			hasUsers = count > 0

			if !appConfig.Auth.DisableLocalAuth {
				providers = append(providers, auth.ProviderLocal)
			}
			if appConfig.Auth.GitHubClientID != "" {
				providers = append(providers, auth.ProviderGitHub)
			}
			if appConfig.Auth.OIDCClientID != "" {
				providers = append(providers, auth.ProviderOIDC)
			}
		}

		registrationMode := ""
		if authEnabled {
			registrationMode = appConfig.Auth.RegistrationMode
			if registrationMode == "" {
				registrationMode = "approval"
			}
		}

		resp := map[string]any{
			"authEnabled":          authEnabled,
			"staticApiKeyRequired": !authEnabled && len(appConfig.ApiKeys) > 0,
			"providers":            providers,
			"hasUsers":             hasUsers,
			"registrationMode":     registrationMode,
			"smtpEnabled":          authEmailEnabled(appConfig),
		}

		// Include current user if authenticated
		user := auth.GetUser(c)
		if user != nil {
			userResp := map[string]any{
				"id":             user.ID,
				"email":          user.Email,
				"name":           user.Name,
				"avatarUrl":      user.AvatarURL,
				"role":           user.Role,
				"provider":       user.Provider,
				"browserSession": auth.GetSource(c) == auth.UsageSourceWeb && !auth.HeaderAuthenticated(c),
			}
			if authEnabled {
				userResp["permissions"] = auth.GetPermissionMapForUser(db, user)
			}
			resp["user"] = userResp
		} else {
			resp["user"] = nil
		}

		return c.JSON(http.StatusOK, resp)
	})

	// Rate limiter for auth endpoints: 5 attempts per minute per IP
	authRL := newRateLimiter(1*time.Minute, 5)
	authRateLimitMw := rateLimitMiddleware(authRL)

	// Separate, more permissive limiter for OAuth/OIDC callbacks. Corporate
	// SSO often funnels many real users through one outbound IP, so the 5/min
	// password-style cap is too tight here; 60/min still bounds a flood that
	// would otherwise pin token-exchange traffic to the IdP.
	oauthRL := newRateLimiter(1*time.Minute, 60)
	oauthRateLimitMw := rateLimitMiddleware(oauthRL)

	// Start background goroutine to periodically prune stale IP entries
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-appConfig.Context.Done():
				return
			case <-ticker.C:
				authRL.cleanup()
				oauthRL.cleanup()
			}
		}
	}()

	// POST /api/auth/token-login - authenticate with API key/token.
	// Registered when auth DB or legacy API keys are configured.
	if db != nil || len(appConfig.ApiKeys) > 0 {
		e.POST("/api/auth/token-login", func(c echo.Context) error {
			var body struct {
				Token string `json:"token"`
			}
			if err := c.Bind(&body); err != nil || strings.TrimSpace(body.Token) == "" {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "token is required"})
			}

			token := strings.TrimSpace(body.Token)

			// Try as user API key (only when auth DB is available)
			if db != nil {
				if apiKey, err := auth.ValidateAPIKey(db, token, appConfig.Auth.APIKeyHMACSecret); err == nil {
					sessionID, err := auth.CreateSession(db, apiKey.User.ID, appConfig.Auth.APIKeyHMACSecret)
					if err != nil {
						return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
					}
					auth.SetSessionCookie(c, sessionID)
					return c.JSON(http.StatusOK, map[string]any{
						"user": map[string]any{
							"id":    apiKey.User.ID,
							"email": apiKey.User.Email,
							"name":  apiKey.User.Name,
							"role":  apiKey.User.Role,
						},
					})
				}
			}

			// Try as legacy API key
			if len(appConfig.ApiKeys) > 0 && isValidLegacyKey(token, appConfig) {
				auth.SetTokenCookie(c, token)
				return c.JSON(http.StatusOK, map[string]any{
					"user": map[string]any{
						"id":   "legacy-api-key",
						"name": "API Key User",
						"role": auth.RoleAdmin,
					},
				})
			}

			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid token"})
		}, authRateLimitMw)
	}

	// Remaining routes require auth DB
	if db == nil {
		return
	}

	// Set up OAuth manager when any OAuth/OIDC provider is configured
	if appConfig.Auth.GitHubClientID != "" || appConfig.Auth.OIDCClientID != "" {
		oauthMgr, err := auth.NewOAuthManager(
			appConfig.ExternalBaseURL,
			auth.OAuthParams{
				GitHubClientID:     appConfig.Auth.GitHubClientID,
				GitHubClientSecret: appConfig.Auth.GitHubClientSecret,
				GitHubAllowedOrgs:  appConfig.Auth.GitHubAllowedOrgs,
				OIDCIssuer:         appConfig.Auth.OIDCIssuer,
				OIDCClientID:       appConfig.Auth.OIDCClientID,
				OIDCClientSecret:   appConfig.Auth.OIDCClientSecret,
				LocalAuth:          !appConfig.Auth.DisableLocalAuth,
				LinkVerifiedEmail:  appConfig.Auth.LinkVerifiedEmail,
			},
		)
		if err == nil {
			if appConfig.Auth.GitHubClientID != "" {
				e.GET("/api/auth/github/login", oauthMgr.LoginHandler(auth.ProviderGitHub))
				e.GET("/api/auth/github/callback", oauthMgr.CallbackHandler(
					auth.ProviderGitHub, db, appConfig.Auth.AdminEmail, appConfig.Auth.RegistrationMode, appConfig.Auth.APIKeyHMACSecret,
				), oauthRateLimitMw)
			}
			if appConfig.Auth.OIDCClientID != "" {
				e.GET("/api/auth/oidc/login", oauthMgr.LoginHandler(auth.ProviderOIDC))
				e.GET("/api/auth/oidc/callback", oauthMgr.CallbackHandler(
					auth.ProviderOIDC, db, appConfig.Auth.AdminEmail, appConfig.Auth.RegistrationMode, appConfig.Auth.APIKeyHMACSecret,
				), oauthRateLimitMw)
			}
		}
	}

	// POST /api/auth/register - public, email/password registration
	e.POST("/api/auth/register", func(c echo.Context) error {
		if appConfig.Auth.DisableLocalAuth {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "local registration is disabled"})
		}

		var body struct {
			Email                   string `json:"email"`
			Password                string `json:"password"`
			Name                    string `json:"name"`
			InviteCode              string `json:"inviteCode"`
			AcknowledgeWeakPassword bool   `json:"acknowledge_weak_password"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}

		body.Email = strings.ToLower(strings.TrimSpace(body.Email))
		body.Name = strings.TrimSpace(body.Name)
		body.InviteCode = strings.TrimSpace(body.InviteCode)

		if body.Email == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "email is required"})
		}
		if _, err := mail.ParseAddress(body.Email); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid email address"})
		}
		if err := auth.ValidatePasswordStrength(body.Password, auth.PasswordPolicy{AllowWeak: body.AcknowledgeWeakPassword}); err != nil {
			return c.JSON(http.StatusBadRequest, auth.PasswordError(err))
		}

		hash, err := auth.HashPassword(body.Password)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		}

		name := body.Name
		if name == "" {
			name = body.Email
		}

		// Wrap user creation in a transaction to prevent admin bootstrap race (#2)
		var user *auth.User
		var validInvite *auth.InviteCode
		var status string

		txErr := auth.WithUserSeats(db, func(tx *gorm.DB) error {
			// Check for duplicate email with local provider (#6: return generic response)
			var existing auth.User
			if err := tx.Where("email = ? AND provider = ?", body.Email, auth.ProviderLocal).First(&existing).Error; err == nil {
				// Account exists — return nil to signal generic success
				user = nil
				return nil
			}

			// Refuse a new account when the user limit is reached. This runs
			// before any invite is consumed.
			if err := auth.LockUserSeats(tx); err != nil {
				return err
			}
			if err := auth.CheckUserSeat(tx); err != nil {
				return err
			}

			// Local registration proves control of a password, not of the email
			// address. Only verified OAuth/OIDC claims may use AdminEmail for role
			// assignment; otherwise anyone could register the configured address
			// and become an administrator.
			role := auth.AssignRole(tx, body.Email, "")

			// Determine status based on registration mode and invite code
			status = auth.StatusActive

			if auth.NeedsInviteOrApproval(tx, body.Email, "", appConfig.Auth.RegistrationMode) {
				if appConfig.Auth.RegistrationMode == "invite" && body.InviteCode == "" {
					return fmt.Errorf("invite_required")
				}

				if body.InviteCode != "" {
					invite, err := auth.ValidateInvite(tx, body.InviteCode, appConfig.Auth.APIKeyHMACSecret)
					if err != nil {
						return fmt.Errorf("invalid_invite")
					}
					validInvite = invite
					status = auth.StatusActive
				} else {
					status = auth.StatusPending
				}
			}

			user = &auth.User{
				ID:           uuid.New().String(),
				Email:        body.Email,
				Name:         name,
				Provider:     auth.ProviderLocal,
				Subject:      body.Email,
				PasswordHash: hash,
				Role:         role,
				Status:       status,
			}
			if err := tx.Create(user).Error; err != nil {
				return fmt.Errorf("failed to create user: %w", err)
			}

			if validInvite != nil {
				auth.ConsumeInvite(tx, validInvite, user.ID)
			}

			return nil
		})

		if txErr != nil {
			if errors.Is(txErr, auth.ErrUserLimit) {
				return c.JSON(http.StatusForbidden, map[string]string{
					"error":   "user_limit_reached",
					"message": "This server has reached its user limit. Ask an administrator.",
				})
			}
			msg := txErr.Error()
			if msg == "invite_required" {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "an invite code is required to register"})
			}
			if msg == "invalid_invite" {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid or expired invite code"})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create user"})
		}

		// user == nil means duplicate email — return generic success (#6)
		if user == nil {
			return c.JSON(http.StatusCreated, map[string]any{
				"message": "registration processed",
			})
		}

		if status == auth.StatusPending {
			return c.JSON(http.StatusOK, map[string]any{
				"message": "registration successful, awaiting admin approval",
				"pending": true,
			})
		}

		sessionID, err := auth.CreateSession(db, user.ID, appConfig.Auth.APIKeyHMACSecret)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		}
		auth.SetSessionCookie(c, sessionID)

		return c.JSON(http.StatusCreated, map[string]any{
			"user": map[string]any{
				"id":    user.ID,
				"email": user.Email,
				"name":  user.Name,
				"role":  user.Role,
			},
		})
	}, authRateLimitMw)

	// POST /api/auth/login - public, email/password login
	e.POST("/api/auth/login", func(c echo.Context) error {
		if appConfig.Auth.DisableLocalAuth {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "local login is disabled, please use OAuth"})
		}

		var body struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}

		body.Email = strings.ToLower(strings.TrimSpace(body.Email))

		if body.Email == "" || body.Password == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "email and password are required"})
		}

		var user auth.User
		if err := db.Where("email = ? AND provider = ?", body.Email, auth.ProviderLocal).First(&user).Error; err != nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid email or password"})
		}

		if !auth.CheckPassword(user.PasswordHash, body.Password) {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid email or password"})
		}

		if user.Status == auth.StatusPending {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "account pending admin approval"})
		}

		sessionID, err := auth.CreatePasswordSession(db, user.ID, user.CredentialVersion, appConfig.Auth.APIKeyHMACSecret)
		if err != nil {
			if errors.Is(err, auth.ErrCredentialsChanged) {
				return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid email or password"})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		}
		auth.SetSessionCookie(c, sessionID)

		return c.JSON(http.StatusOK, map[string]any{
			"user": map[string]any{
				"id":    user.ID,
				"email": user.Email,
				"name":  user.Name,
				"role":  user.Role,
			},
		})
	}, authRateLimitMw)

	// POST /api/auth/logout - requires auth
	e.POST("/api/auth/logout", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		// Delete session from cookie
		if cookie, err := c.Cookie("session"); err == nil && cookie.Value != "" {
			auth.DeleteSession(db, cookie.Value, appConfig.Auth.APIKeyHMACSecret)
		}
		auth.ClearSessionCookie(c)

		return c.JSON(http.StatusOK, map[string]string{"message": "logged out"})
	})

	// GET /api/auth/me - requires auth
	e.GET("/api/auth/me", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		resp := map[string]any{
			"id":          user.ID,
			"email":       user.Email,
			"name":        user.Name,
			"avatarUrl":   user.AvatarURL,
			"role":        user.Role,
			"provider":    user.Provider,
			"permissions": auth.GetPermissionMapForUser(db, user),
		}
		if quotas, err := auth.GetQuotaStatuses(db, user.ID); err == nil {
			resp["quotas"] = quotas
		}
		return c.JSON(http.StatusOK, resp)
	})

	// GET /api/auth/quota - view own quota status
	e.GET("/api/auth/quota", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}
		quotas, err := auth.GetQuotaStatuses(db, user.ID)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get quota status"})
		}
		return c.JSON(http.StatusOK, map[string]any{"quotas": quotas})
	})

	// PUT /api/auth/profile - update user profile (name, avatar_url)
	e.PUT("/api/auth/profile", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		var body struct {
			Name      string `json:"name"`
			AvatarURL string `json:"avatar_url"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}

		name := strings.TrimSpace(body.Name)
		if name == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
		}

		avatarURL := strings.TrimSpace(body.AvatarURL)
		if len(avatarURL) > 512 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "avatar URL must be at most 512 characters"})
		}

		updates := map[string]any{
			"name":       name,
			"avatar_url": avatarURL,
		}

		if err := db.Model(&auth.User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update profile"})
		}

		return c.JSON(http.StatusOK, map[string]any{
			"message":   "profile updated",
			"name":      name,
			"avatarUrl": avatarURL,
		})
	})

	// PUT /api/auth/password - change password (local users only) (#4: add rate limiting)
	e.PUT("/api/auth/password", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		if user.Provider != auth.ProviderLocal {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "password change is only available for local accounts"})
		}

		var body struct {
			CurrentPassword         string `json:"current_password"`
			NewPassword             string `json:"new_password"`
			AcknowledgeWeakPassword bool   `json:"acknowledge_weak_password"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}

		if body.CurrentPassword == "" || body.NewPassword == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "current and new passwords are required"})
		}

		if err := auth.ValidatePasswordStrength(body.NewPassword, auth.PasswordPolicy{AllowWeak: body.AcknowledgeWeakPassword}); err != nil {
			return c.JSON(http.StatusBadRequest, auth.PasswordError(err))
		}

		// Verify current password
		if !auth.CheckPassword(user.PasswordHash, body.CurrentPassword) {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "current password is incorrect"})
		}

		hash, err := auth.HashPassword(body.NewPassword)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		}

		newSessionID, err := auth.ChangePassword(db, user.ID, hash, user.CredentialVersion, appConfig.Auth.APIKeyHMACSecret)
		if err != nil {
			if errors.Is(err, auth.ErrCredentialsChanged) {
				return c.JSON(http.StatusConflict, map[string]string{"error": "credentials changed; retry with the current password"})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		}
		auth.SetSessionCookie(c, newSessionID)

		return c.JSON(http.StatusOK, map[string]string{"message": "password updated"})
	}, authRateLimitMw)

	// DELETE /api/auth/sessions - revoke all sessions for the current user
	e.DELETE("/api/auth/sessions", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		newSessionID, err := auth.RevokeUserSessions(db, user.ID, appConfig.Auth.APIKeyHMACSecret)
		if err != nil {
			auth.ClearSessionCookie(c)
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		}
		auth.SetSessionCookie(c, newSessionID)

		return c.JSON(http.StatusOK, map[string]string{"message": "all other sessions revoked"})
	})

	// POST /api/auth/api-keys - create API key (#8: expiration support)
	e.POST("/api/auth/api-keys", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		var body struct {
			Name      string `json:"name"`
			ExpiresIn string `json:"expiresIn"` // duration like "30d", "90d", "1y"
			ExpiresAt string `json:"expiresAt"` // ISO timestamp
		}
		if err := c.Bind(&body); err != nil || body.Name == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
		}

		// Determine expiration
		var expiresAt *time.Time
		if body.ExpiresAt != "" {
			t, err := time.Parse(time.RFC3339, body.ExpiresAt)
			if err != nil {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid expiresAt format, use RFC3339"})
			}
			expiresAt = &t
		} else if body.ExpiresIn != "" {
			dur, err := parseDuration(body.ExpiresIn)
			if err != nil {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid expiresIn format"})
			}
			t := time.Now().Add(dur)
			expiresAt = &t
		} else if appConfig.Auth.DefaultAPIKeyExpiry != "" {
			dur, err := parseDuration(appConfig.Auth.DefaultAPIKeyExpiry)
			if err == nil {
				t := time.Now().Add(dur)
				expiresAt = &t
			}
		}

		plaintext, record, err := auth.CreateAPIKey(db, user.ID, body.Name, user.Role, appConfig.Auth.APIKeyHMACSecret, expiresAt)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create API key"})
		}

		resp := map[string]any{
			"key":       plaintext, // shown once
			"id":        record.ID,
			"name":      record.Name,
			"keyPrefix": record.KeyPrefix,
			"role":      record.Role,
			"createdAt": record.CreatedAt,
		}
		if record.ExpiresAt != nil {
			resp["expiresAt"] = record.ExpiresAt
		}

		return c.JSON(http.StatusCreated, resp)
	})

	// GET /api/auth/api-keys - list user's API keys
	e.GET("/api/auth/api-keys", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		keys, err := auth.ListAPIKeys(db, user.ID)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list API keys"})
		}

		result := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			entry := map[string]any{
				"id":        k.ID,
				"name":      k.Name,
				"keyPrefix": k.KeyPrefix,
				"role":      k.Role,
				"createdAt": k.CreatedAt,
				"lastUsed":  k.LastUsed,
				"disabled":  k.Disabled,
			}
			if k.ExpiresAt != nil {
				entry["expiresAt"] = k.ExpiresAt
			}
			if k.PausedUntil != nil {
				entry["pausedUntil"] = k.PausedUntil
			}
			result = append(result, entry)
		}

		return c.JSON(http.StatusOK, map[string]any{"keys": result})
	})

	// DELETE /api/auth/api-keys/:id - revoke API key
	e.DELETE("/api/auth/api-keys/:id", revokeAPIKeyHandler(db, clientJobsCanceller(app)))

	// PATCH /api/auth/api-keys/:id - pause or resume an API key
	e.PATCH("/api/auth/api-keys/:id", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		var body struct {
			Disabled    bool    `json:"disabled"`
			PausedUntil *string `json:"paused_until"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}

		var pausedUntil *time.Time
		if body.PausedUntil != nil && *body.PausedUntil != "" {
			t, err := time.Parse(time.RFC3339, *body.PausedUntil)
			if err != nil {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid paused_until format, use RFC3339"})
			}
			pausedUntil = &t
		}

		if err := auth.SetAPIKeyPause(db, c.Param("id"), user.ID, body.Disabled, pausedUntil); err != nil {
			if errors.Is(err, auth.ErrPauseInPast) {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
			}
			return c.JSON(http.StatusNotFound, map[string]string{"error": "API key not found"})
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "API key updated"})
	})

	// Usage endpoints
	// GET /api/auth/usage - user's own usage
	e.GET("/api/auth/usage", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		period := c.QueryParam("period")
		if period == "" {
			period = "month"
		}
		groupBy, err := auth.NormalizeUsageGroupBy(c.QueryParam("group_by"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}

		buckets, err := auth.GetUserUsageGrouped(db, user.ID, period, groupBy)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get usage"})
		}

		totals := auth.UsageTotals{}
		for _, b := range buckets {
			totals.PromptTokens += b.PromptTokens
			totals.CompletionTokens += b.CompletionTokens
			totals.TotalTokens += b.TotalTokens
			totals.RequestCount += b.RequestCount
		}

		return c.JSON(http.StatusOK, map[string]any{
			"usage":  buckets,
			"totals": totals,
		})
	})

	// GET /api/auth/usage/sources - caller's per-source breakdown (no legacy)
	e.GET("/api/auth/usage/sources", func(c echo.Context) error {
		user := auth.GetUser(c)
		if user == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}

		period := c.QueryParam("period")
		if period == "" {
			period = "month"
		}

		buckets, totals, err := auth.GetUserUsageBySource(db, user.ID, period)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get usage"})
		}

		return c.JSON(http.StatusOK, map[string]any{
			"buckets":   buckets,
			"totals":    totals,
			"truncated": false,
		})
	})

	// Admin endpoints
	adminMw := auth.RequireAdmin()

	// GET /api/auth/admin/features - returns feature metadata and available models
	e.GET("/api/auth/admin/features", AdminFeaturesHandler(db, func() []string {
		if app.ModelConfigLoader() == nil || app.ModelLoader() == nil {
			return nil
		}
		names, err := galleryop.ListModels(
			app.ModelConfigLoader(), app.ModelLoader(), nil, galleryop.SKIP_IF_CONFIGURED,
		)
		if err != nil {
			return nil
		}
		return names
	}, app.InstalledAddonMeta), adminMw)

	// GET /api/auth/user-limit - the account limit and the places used
	e.GET("/api/auth/user-limit", UserLimitHandler(db), adminMw)

	// PUT /api/auth/admin/features/:feature/default - change the default of a feature
	e.PUT("/api/auth/admin/features/:feature/default", AdminSetFeatureDefaultHandler(db), adminMw)

	// GET /api/auth/admin/users - list all users
	e.GET("/api/auth/admin/users", AdminListUsersHandler(db), adminMw)

	// PUT /api/auth/admin/users/:id/role - change user role
	e.PUT("/api/auth/admin/users/:id/role", func(c echo.Context) error {
		currentUser := auth.GetUser(c)
		targetID := c.Param("id")

		if currentUser.ID == targetID {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "cannot change your own role"})
		}

		var body struct {
			Role string `json:"role"`
		}
		if err := c.Bind(&body); err != nil || (body.Role != auth.RoleAdmin && body.Role != auth.RoleUser) {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "role must be 'admin' or 'user'"})
		}

		result := db.Model(&auth.User{}).Where("id = ?", targetID).Update("role", body.Role)
		if result.RowsAffected == 0 {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "role updated"})
	}, adminMw)

	// PUT /api/auth/admin/users/:id/status - change user status (approve/disable)
	e.PUT("/api/auth/admin/users/:id/status", func(c echo.Context) error {
		currentUser := auth.GetUser(c)
		targetID := c.Param("id")

		if currentUser.ID == targetID {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "cannot change your own status"})
		}

		var body struct {
			Status string `json:"status"`
		}
		if err := c.Bind(&body); err != nil || (body.Status != auth.StatusActive && body.Status != auth.StatusDisabled) {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "status must be 'active' or 'disabled'"})
		}

		result := db.Model(&auth.User{}).Where("id = ?", targetID).Update("status", body.Status)
		if result.RowsAffected == 0 {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}
		if body.Status == auth.StatusDisabled {
			revokeUserP2PDevices(c, app, targetID, currentUser.ID)
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "status updated"})
	}, adminMw)

	// PUT /api/auth/admin/users/:id/password - admin reset user password
	e.PUT("/api/auth/admin/users/:id/password", func(c echo.Context) error {
		currentUser := auth.GetUser(c)
		targetID := c.Param("id")

		if currentUser.ID == targetID {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "cannot reset your own password via this endpoint, use self-service password change"})
		}

		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}

		if target.Provider != auth.ProviderLocal {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "password reset is only available for local accounts"})
		}

		var body struct {
			Password                string `json:"password"`
			AcknowledgeWeakPassword bool   `json:"acknowledge_weak_password"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}

		if err := auth.ValidatePasswordStrength(body.Password, auth.PasswordPolicy{AllowWeak: body.AcknowledgeWeakPassword}); err != nil {
			return c.JSON(http.StatusBadRequest, auth.PasswordError(err))
		}

		hash, err := auth.HashPassword(body.Password)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		}

		if err := auth.ReplacePassword(db, targetID, hash); err != nil {
			status, msg := adminPasswordResetError(err)
			return c.JSON(status, map[string]string{"error": msg})
		}

		return c.JSON(http.StatusOK, map[string]string{"message": "password reset successfully"})
	}, adminMw)

	// DELETE /api/auth/admin/users/:id - delete user
	e.DELETE("/api/auth/admin/users/:id", func(c echo.Context) error {
		currentUser := auth.GetUser(c)
		targetID := c.Param("id")

		if currentUser.ID == targetID {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "cannot delete yourself"})
		}

		if err := auth.DeleteUserCascade(db, targetID); err != nil {
			if err == gorm.ErrRecordNotFound {
				return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to delete user: " + err.Error()})
		}
		revokeUserP2PDevices(c, app, targetID, currentUser.ID)

		return c.JSON(http.StatusOK, map[string]string{"message": "user deleted"})
	}, adminMw)

	// GET /api/auth/admin/users/:id/permissions - get user permissions
	e.GET("/api/auth/admin/users/:id/permissions", AdminUserPermissionsHandler(db), adminMw)

	// PUT /api/auth/admin/users/:id/permissions - replace user permissions
	e.PUT("/api/auth/admin/users/:id/permissions", AdminSetUserPermissionsHandler(db), adminMw)

	// PUT /api/auth/admin/users/:id/models - update user model allowlist
	e.PUT("/api/auth/admin/users/:id/models", func(c echo.Context) error {
		targetID := c.Param("id")
		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}

		var allowlist auth.ModelAllowlist
		if err := c.Bind(&allowlist); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}

		if err := auth.UpdateModelAllowlist(db, targetID, allowlist); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update model allowlist"})
		}

		return c.JSON(http.StatusOK, map[string]any{
			"message":        "model allowlist updated",
			"user_id":        targetID,
			"allowed_models": allowlist,
		})
	}, adminMw)

	// PUT /api/auth/admin/users/:id/addons - update user add-on access
	e.PUT("/api/auth/admin/users/:id/addons", AdminSetUserAddonsHandler(db, app.SaveUserAddons), adminMw)

	// GET /api/auth/admin/users/:id/quotas - list user's quota rules
	e.GET("/api/auth/admin/users/:id/quotas", func(c echo.Context) error {
		targetID := c.Param("id")
		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}
		quotas, err := auth.GetQuotaStatuses(db, targetID)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get quotas"})
		}
		return c.JSON(http.StatusOK, map[string]any{"quotas": quotas})
	}, adminMw)

	// PUT /api/auth/admin/users/:id/quotas - upsert quota rule (by user+model)
	e.PUT("/api/auth/admin/users/:id/quotas", func(c echo.Context) error {
		targetID := c.Param("id")
		var target auth.User
		if err := db.First(&target, "id = ?", targetID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "user not found"})
		}

		var body struct {
			Model          string `json:"model"`
			MaxRequests    *int64 `json:"max_requests"`
			MaxTotalTokens *int64 `json:"max_total_tokens"`
			Window         string `json:"window"`
		}
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		}
		if body.Window == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "window is required"})
		}

		windowSecs, err := auth.ParseWindowDuration(body.Window)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}

		rule, err := auth.CreateOrUpdateQuotaRule(db, targetID, body.Model, body.MaxRequests, body.MaxTotalTokens, windowSecs)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to save quota rule"})
		}

		return c.JSON(http.StatusOK, map[string]any{
			"message": "quota rule saved",
			"quota":   rule,
		})
	}, adminMw)

	// DELETE /api/auth/admin/users/:id/quotas/:quota_id - delete a quota rule
	e.DELETE("/api/auth/admin/users/:id/quotas/:quota_id", func(c echo.Context) error {
		targetID := c.Param("id")
		quotaID := c.Param("quota_id")
		if err := auth.DeleteQuotaRule(db, quotaID, targetID); err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "quota rule not found"})
		}
		return c.JSON(http.StatusOK, map[string]string{"message": "quota rule deleted"})
	}, adminMw)

	// GET /api/auth/admin/usage - all users' usage (admin only)
	e.GET("/api/auth/admin/usage", func(c echo.Context) error {
		period := c.QueryParam("period")
		if period == "" {
			period = "month"
		}
		groupBy, err := auth.NormalizeUsageGroupBy(c.QueryParam("group_by"))
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		userID := c.QueryParam("user_id")

		buckets, err := auth.GetAllUsageGrouped(db, period, userID, groupBy)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get usage"})
		}

		totals := auth.UsageTotals{}
		for _, b := range buckets {
			totals.PromptTokens += b.PromptTokens
			totals.CompletionTokens += b.CompletionTokens
			totals.TotalTokens += b.TotalTokens
			totals.RequestCount += b.RequestCount
		}

		return c.JSON(http.StatusOK, map[string]any{
			"usage":  buckets,
			"totals": totals,
		})
	}, adminMw)

	// GET /api/auth/admin/usage/sources - all users' per-source breakdown (admin only)
	e.GET("/api/auth/admin/usage/sources", func(c echo.Context) error {
		period := c.QueryParam("period")
		if period == "" {
			period = "month"
		}
		userID := c.QueryParam("user_id")
		apiKeyID := c.QueryParam("api_key_id")

		buckets, totals, truncated, err := auth.GetAllUsageBySource(db, period, userID, apiKeyID)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to get usage"})
		}

		return c.JSON(http.StatusOK, map[string]any{
			"buckets":   buckets,
			"totals":    totals,
			"truncated": truncated,
		})
	}, adminMw)

	// --- Invite management endpoints ---

	// POST /api/auth/admin/invites - create invite (admin only)
	e.POST("/api/auth/admin/invites", func(c echo.Context) error {
		admin := auth.GetUser(c)
		if admin == nil {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
		}
		var body struct {
			ExpiresInHours int    `json:"expiresInHours"`
			Email          string `json:"email"`
		}
		_ = c.Bind(&body)
		if body.ExpiresInHours <= 0 {
			body.ExpiresInHours = 168 // 7 days default
		}
		recipient := strings.ToLower(strings.TrimSpace(body.Email))
		if recipient != "" {
			if _, err := mail.ParseAddress(recipient); err != nil {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid email address"})
			}
		}

		codeBytes := make([]byte, 32)
		if _, err := rand.Read(codeBytes); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to generate invite code"})
		}
		plaintext := hex.EncodeToString(codeBytes)
		codeHash := auth.HashAPIKey(plaintext, appConfig.Auth.APIKeyHMACSecret)

		invite := &auth.InviteCode{
			ID:         uuid.New().String(),
			Code:       codeHash,
			CodePrefix: plaintext[:8],
			ExpiresAt:  time.Now().Add(time.Duration(body.ExpiresInHours) * time.Hour),
		}
		// The static API key user has no users row; naming it would violate
		// the creator foreign key, so its invites carry no creator.
		if admin.ID != "legacy-api-key" {
			invite.CreatedBy = &admin.ID
		}
		if err := db.Create(invite).Error; err != nil {
			xlog.Error("failed to create invite", "creator", admin.ID, "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to create invite"})
		}

		emailSent := false
		if recipient != "" && authEmailEnabled(appConfig) {
			inviteURL := authEmailBaseURL(appConfig) + "/invite/" + plaintext
			if err := auth.NewSMTPMailer(appConfig.Auth.SMTP).SendInviteEmail(recipient, inviteURL, invite.ExpiresAt); err != nil {
				xlog.Warn("failed to send invite email", "invite", invite.ID, "error", err)
			} else {
				emailSent = true
			}
		}

		return c.JSON(http.StatusCreated, map[string]any{
			"id":        invite.ID,
			"code":      plaintext,
			"expiresAt": invite.ExpiresAt,
			"createdAt": invite.CreatedAt,
			"emailSent": emailSent,
		})
	}, adminMw)

	// GET /api/auth/admin/invites - list all invites (admin only)
	e.GET("/api/auth/admin/invites", func(c echo.Context) error {
		var invites []auth.InviteCode
		if err := db.Preload("Creator").Preload("Consumer").Order("created_at DESC").Find(&invites).Error; err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to list invites"})
		}

		result := make([]map[string]any, 0, len(invites))
		for _, inv := range invites {
			entry := map[string]any{
				"id":         inv.ID,
				"codePrefix": inv.CodePrefix,
				"expiresAt":  inv.ExpiresAt,
				"createdAt":  inv.CreatedAt,
				"usedAt":     inv.UsedAt,
				"createdBy":  nil,
			}
			if inv.Creator != nil {
				entry["createdBy"] = map[string]any{
					"id":   inv.Creator.ID,
					"name": inv.Creator.Name,
				}
			}
			if inv.UsedBy != nil && inv.Consumer != nil {
				entry["usedBy"] = map[string]any{
					"id":   inv.Consumer.ID,
					"name": inv.Consumer.Name,
				}
			} else {
				entry["usedBy"] = nil
			}
			result = append(result, entry)
		}

		return c.JSON(http.StatusOK, map[string]any{"invites": result})
	}, adminMw)

	// DELETE /api/auth/admin/invites/:id - revoke unused invite (admin only)
	e.DELETE("/api/auth/admin/invites/:id", func(c echo.Context) error {
		inviteID := c.Param("id")

		var invite auth.InviteCode
		if err := db.First(&invite, "id = ?", inviteID).Error; err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "invite not found"})
		}
		if invite.UsedBy != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "cannot revoke a used invite"})
		}

		db.Delete(&invite)
		return c.JSON(http.StatusOK, map[string]string{"message": "invite revoked"})
	}, adminMw)

	// Password reset and the SMTP test. See auth_email.go.
	e.POST("/api/auth/forgot-password", ForgotPasswordHandler(db, appConfig), authRateLimitMw)
	e.POST("/api/auth/reset-password", ResetPasswordHandler(db, appConfig), authRateLimitMw)
	e.POST("/api/auth/admin/smtp/test", AdminSMTPTestHandler(appConfig), adminMw)

	// Note: GET /api/auth/invite/:code/check endpoint removed (#5) —
	// invite codes are validated only during registration.
}

// isValidLegacyKey checks if the key matches any configured API key
// using constant-time comparison.
func isValidLegacyKey(token string, appConfig *config.ApplicationConfig) bool {
	for _, validKey := range appConfig.ApiKeys {
		if subtle.ConstantTimeCompare([]byte(token), []byte(validKey)) == 1 {
			return true
		}
	}
	return false
}

// adminPasswordResetError maps a failed administrative password reset to its
// HTTP status and message. The account can be deleted or switch to another
// provider between the route's checks and the reset transaction.
func adminPasswordResetError(err error) (int, string) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return http.StatusNotFound, "user not found"
	case errors.Is(err, auth.ErrPasswordAccountNotLocal):
		return http.StatusBadRequest, "password reset is only available for local accounts"
	case errors.Is(err, auth.ErrCredentialsChanged):
		return http.StatusConflict, "the account changed during the reset, try again"
	}
	return http.StatusInternalServerError, "failed to update password"
}
