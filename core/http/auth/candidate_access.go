package auth

import (
	"net/http"
	"slices"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
)

// ModelDenied says why a user may not use a model that was chosen after the
// request was admitted.
type ModelDenied struct {
	Status     int
	Type       string
	Message    string
	RetryAfter int64 // seconds, for Status 429
}

func (e *ModelDenied) Error() string { return e.Message }

// CheckModelAccess applies the per-user model allowlist and the quota rules to
// a model that is chosen after the request passed the global middlewares, such
// as the candidate a router model picks. RequireModelAccess and RequireQuota
// run before routing and only see the model the client asked for (the router
// model), so without this check a user allowed to call a router reaches every
// one of its candidates and a quota on a candidate never applies.
//
// It returns nil when the model may be used. Admins, client keys and requests
// without an authenticated user are not restricted, as in the global
// middlewares.
func CheckModelAccess(c echo.Context, db *gorm.DB, model string) *ModelDenied {
	if db == nil || model == "" {
		return nil
	}
	user := GetUser(c)
	if user == nil || user.Role == RoleAdmin || ClientKey(c) != nil {
		return nil
	}
	perm, err := GetCachedUserPermissions(c, db, user.ID)
	if err != nil {
		return &ModelDenied{Status: http.StatusInternalServerError, Type: "server_error", Message: "failed to check permissions"}
	}
	if perm.AllowedModels.Enabled && !slices.Contains(perm.AllowedModels.Models, model) {
		return &ModelDenied{Status: http.StatusForbidden, Type: "authorization_error", Message: "access denied to model: " + model}
	}
	if exceeded, retryAfter, msg := modelQuotaExceeded(db, user.ID, model); exceeded {
		return &ModelDenied{Status: http.StatusTooManyRequests, Type: "quota_exceeded", Message: msg, RetryAfter: retryAfter}
	}
	return nil
}
