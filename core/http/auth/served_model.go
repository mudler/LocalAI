package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/schema"
	"gorm.io/gorm"
)

// Context keys through which the global middlewares tell the handlers what
// they need to check the model they serve.
const (
	contextKeyModelDB       = "auth_model_db"
	contextKeyCountedModels = "auth_quota_counted_models"
)

// AuthorizeServedModel applies the per-user model allowlist and the quotas of
// one model to the model a handler is about to serve. A handler calls it with
// the name it resolved with its own binder, so the model that is authorised and
// counted is the model that runs. The global middlewares run earlier and only
// see what the request carries, which can differ.
//
// names are the spellings of that one model: the requested name, then the name
// used for the lookup when the two differ. A quota rule that RequireQuota
// already counted for the request is not counted again. Client keys have their
// own check (CheckClientModel).
func AuthorizeServedModel(c echo.Context, names ...string) *ModelDenied {
	db, _ := c.Get(contextKeyModelDB).(*gorm.DB)
	user := GetUser(c)
	if db == nil || user == nil || user.Role == RoleAdmin || ClientKey(c) != nil {
		return nil
	}
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "" })
	if len(names) == 0 {
		return nil
	}
	perm, err := GetCachedUserPermissions(c, db, user.ID)
	if err != nil {
		return permissionsDenied()
	}
	served := names[len(names)-1]
	if perm.AllowedModels.Enabled && !slices.ContainsFunc(names, func(n string) bool {
		return slices.Contains(perm.AllowedModels.Models, n)
	}) {
		return modelNotAllowed(served)
	}
	// counted is nil on a route that no quota applies to.
	counted, _ := c.Get(contextKeyCountedModels).(map[string]bool)
	if counted == nil || counted[served] {
		return nil
	}
	if exceeded, retryAfter, msg := modelQuotaExceeded(db, user.ID, served); exceeded {
		return &ModelDenied{Status: http.StatusTooManyRequests, Type: "quota_exceeded", Message: msg, RetryAfter: retryAfter}
	}
	counted[served] = true
	return nil
}

// CheckUserModel is CheckModelAccess for a caller that has no request any more,
// such as a realtime session that changes its model.
func CheckUserModel(db *gorm.DB, user *User, model string) *ModelDenied {
	if db == nil || user == nil || user.Role == RoleAdmin || model == "" {
		return nil
	}
	perm, err := GetUserPermissions(db, user.ID)
	if err != nil {
		return permissionsDenied()
	}
	if perm.AllowedModels.Enabled && !slices.Contains(perm.AllowedModels.Models, model) {
		return modelNotAllowed(model)
	}
	if exceeded, retryAfter, msg := modelQuotaExceeded(db, user.ID, model); exceeded {
		return &ModelDenied{Status: http.StatusTooManyRequests, Type: "quota_exceeded", Message: msg, RetryAfter: retryAfter}
	}
	return nil
}

// ModelDeniedResponse writes a refusal as an API error.
func ModelDeniedResponse(c echo.Context, d *ModelDenied) error {
	if d.Status == http.StatusTooManyRequests && d.RetryAfter > 0 {
		c.Response().Header().Set("Retry-After", fmt.Sprintf("%d", d.RetryAfter))
	}
	return c.JSON(d.Status, schema.ErrorResponse{Error: &schema.APIError{Message: d.Message, Code: d.Status, Type: d.Type}})
}

func permissionsDenied() *ModelDenied {
	return &ModelDenied{Status: http.StatusInternalServerError, Type: "server_error", Message: "failed to check permissions"}
}

func modelNotAllowed(model string) *ModelDenied {
	return &ModelDenied{Status: http.StatusForbidden, Type: "authorization_error", Message: "access denied to model: " + model}
}

// requestModelNames returns the model names a request carries, the one that a
// binder prefers first: the body (JSON or form), then the path parameter, then
// the query. A handler can serve any of them, so the allowlist applies to all.
// The body is put back for the handler.
func requestModelNames(c echo.Context) []string {
	var out []string
	add := func(models ...string) {
		for _, m := range models {
			if m != "" && !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	req := c.Request()
	ct := req.Header.Get(echo.HeaderContentType)
	switch {
	case strings.HasPrefix(ct, echo.MIMEApplicationJSON) && req.Body != nil:
		body, err := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		if err == nil {
			var m struct {
				Model string `json:"model"`
			}
			// Decode, like the binder: it reads the first value only.
			if json.NewDecoder(bytes.NewReader(body)).Decode(&m) == nil {
				add(m.Model)
			}
		}
	case strings.HasPrefix(ct, echo.MIMEMultipartForm), strings.HasPrefix(ct, echo.MIMEApplicationForm):
		c.FormValue("model") // parses the form
		if req.MultipartForm != nil {
			add(req.MultipartForm.Value["model"]...)
		}
		add(req.PostForm["model"]...)
	}
	add(c.Param("model"))
	add(req.URL.Query()["model"]...)
	return out
}
