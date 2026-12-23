// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/builtin"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/pins"
	"gorm.io/gorm"
)

// pinUser is the key of the caller's rows. Without an account database there
// is one local owner, whichever legacy API key the request carries.
func pinUser(c echo.Context, db *gorm.DB) (string, bool) {
	if db == nil {
		return auth.AddonLocalOwnerID, true
	}
	if u := auth.GetUser(c); u != nil {
		return u.ID, true
	}
	return "", false
}

// visibleIDs is the set of add-on IDs the caller may see: the built-in
// entries that pass their gates, plus the apps the owner lists for the caller
// when the caller holds the addons feature. complete is false when the owner
// could not answer; the caller then must not treat the set as complete.
func visibleIDs(c echo.Context, gw *gateway.Gateway, db *gorm.DB, s settings) (set map[string]bool, complete bool, cause error) {
	set = map[string]bool{}
	v, ok := builtinViewer(c, db)
	if !ok {
		return set, false, errNoViewer
	}
	for _, e := range builtin.Visible(v) {
		set[e.ID] = true
	}
	if !v.Admin && (v.Has == nil || !v.Has(auth.FeatureAddons)) {
		return set, true, nil
	}
	if gw == nil {
		return set, true, nil
	}
	a, err := actor(c, db, s)
	if err != nil {
		return set, false, err
	}
	list, err := gw.Apps(c.Request().Context(), a)
	if err != nil {
		return set, false, err
	}
	for _, app := range list.Apps {
		set[app.ID] = true
	}
	return set, true, nil
}

var errNoViewer = errors.New("no viewer")

// readPins answers one stored list, filtered to what the caller may see. key
// picks the list from the caller's ID.
func readPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, key func(string) string, opts []Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		privateHeaders(c)
		user, ok := pinUser(c, db)
		if !ok {
			return failure(c, 401, "Authentication required")
		}
		visible, complete, cause := visibleIDs(c, gw, db, s)
		if !complete {
			// Without the owner's answer the visible set is only the built-in
			// entries. Listing against it would drop the pins of the add-ons
			// and the page would show them as gone. Say the owner did not
			// answer and let the page keep the pins it has.
			return ownerNotAnswering(c, cause)
		}
		list, err := svc.List(c.Request().Context(), key(user), visible)
		if err != nil {
			return failure(c, 503, "Pins unavailable")
		}
		return c.JSON(200, list)
	}
}

type savePins func(ctx context.Context, user string, ids []string, visible map[string]bool) ([]string, error)

// writePins replaces one stored list with the body.
func writePins(gw *gateway.Gateway, db *gorm.DB, save savePins, opts []Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		privateHeaders(c)
		user, ok := pinUser(c, db)
		if !ok {
			return failure(c, 401, "Authentication required")
		}
		var ids []string
		if err := decode(c, &ids); err != nil || ids == nil {
			return failure(c, 400, "A list of add-on IDs is required")
		}
		visible, complete, cause := visibleIDs(c, gw, db, s)
		if !complete {
			// Dropping IDs because the owner did not answer would lose pins.
			return ownerNotAnswering(c, cause)
		}
		saved, err := save(c.Request().Context(), user, ids, visible)
		if errors.Is(err, pins.ErrTooMany) {
			return failure(c, 400, "Too many pins")
		}
		if err != nil {
			return failure(c, 503, "Pins unavailable")
		}
		return c.JSON(200, saved)
	}
}

func ownKey(user string) string { return user }

// GetPins returns the caller's pinned add-on IDs.
// @Summary List the add-ons the caller pinned
// @Description Returns the ordered add-on IDs the caller pinned to the sidebar. The route never pins anything by itself; Studio and Talk are pinned once, at upgrade, for the accounts that existed then. The list holds only IDs the caller may see right now: a hidden or removed add-on is left out and the route does not reveal whether it exists. Needs an authenticated caller and no administrator role.
// @Tags AddonNavigation
// @Produce json
// @Success 200 {array} string "Ordered add-on IDs"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 503 {object} AddonErrorResponse "The pin store is unavailable"
// @Router /api/addons/pins [get]
func GetPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, opts ...Option) echo.HandlerFunc {
	return readPins(gw, db, svc, ownKey, opts)
}

// PutPins replaces the caller's pinned add-on IDs.
// @Summary Replace the add-ons the caller pinned
// @Description Replaces the caller's pins with the ordered list in the body. IDs the caller may not see are dropped without any hint, and pins that are only hidden for now are kept. At most 32 IDs are accepted. Needs an authenticated caller from a same-origin browser request or a credential header, and no administrator role.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param pins body []string true "Ordered add-on IDs"
// @Success 200 {array} string "The saved list the caller can see"
// @Failure 400 {object} AddonErrorResponse "Not a list of strings, or longer than 32"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 503 {object} AddonErrorResponse "The pin store or the add-on owner is unavailable"
// @Router /api/addons/pins [put]
func PutPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, opts ...Option) echo.HandlerFunc {
	return writePins(gw, db, svc.Put, opts)
}

// GetGlobalPins returns the add-ons pinned for everyone.
// @Summary List the add-ons pinned for everyone
// @Description Returns the ordered add-on IDs that an administrator pinned to the sidebar of every account. The list holds only IDs the caller may see right now, so it does not reveal an add-on the caller has no access to. A person removes one of these from their own sidebar with a dismissal. Needs an authenticated caller and no administrator role.
// @Tags AddonNavigation
// @Produce json
// @Success 200 {array} string "Ordered add-on IDs"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 503 {object} AddonErrorResponse "The pin store or the add-on owner is unavailable"
// @Router /api/addons/pins/global [get]
func GetGlobalPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, opts ...Option) echo.HandlerFunc {
	return readPins(gw, db, svc, func(string) string { return pins.GlobalKey }, opts)
}

// PutGlobalPins replaces the add-ons pinned for everyone.
// @Summary Replace the add-ons pinned for everyone
// @Description Replaces the pins that every account sees with the ordered list in the body. At most 8 IDs are accepted (a longer list only when it adds no ID to the stored one), and they do not count against a person's own pins. IDs the caller may not see are dropped, and pins that are only hidden for now are kept. Needs an administrator, from a same-origin browser request or a credential header.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param pins body []string true "Ordered add-on IDs"
// @Success 200 {array} string "The saved list the caller can see"
// @Failure 400 {object} AddonErrorResponse "Not a list of strings, or longer than 8"
// @Failure 401 {object} schema.ErrorResponse "Authentication required"
// @Failure 403 {object} schema.ErrorResponse "Administrator access required"
// @Failure 503 {object} AddonErrorResponse "The pin store or the add-on owner is unavailable"
// @Router /api/addons/pins/global [put]
func PutGlobalPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, opts ...Option) echo.HandlerFunc {
	return writePins(gw, db, func(ctx context.Context, _ string, ids []string, visible map[string]bool) ([]string, error) {
		return svc.PutGlobal(ctx, ids, visible)
	}, opts)
}

// GetDismissedPins returns the admin pins the caller removed.
// @Summary List the admin pins the caller removed from their sidebar
// @Description Returns the add-on IDs that the caller dismissed: they stay out of the caller's sidebar even while an administrator pins them for everyone. Only IDs the caller may see right now are listed. Needs an authenticated caller and no administrator role.
// @Tags AddonNavigation
// @Produce json
// @Success 200 {array} string "Add-on IDs"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 503 {object} AddonErrorResponse "The pin store or the add-on owner is unavailable"
// @Router /api/addons/pins/dismissed [get]
func GetDismissedPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, opts ...Option) echo.HandlerFunc {
	return readPins(gw, db, svc, pins.DismissedKey, opts)
}

// PutDismissedPins replaces the admin pins the caller removed.
// @Summary Replace the admin pins the caller removed from their sidebar
// @Description Replaces the caller's dismissals with the list in the body. A dismissal hides an admin pin for this caller only; leaving an ID out brings the admin pin back. IDs the caller may not see are dropped, and dismissals that are only hidden for now are kept. At most 32 IDs are accepted. Needs an authenticated caller from a same-origin browser request or a credential header, and no administrator role.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param pins body []string true "Add-on IDs"
// @Success 200 {array} string "The saved list the caller can see"
// @Failure 400 {object} AddonErrorResponse "Not a list of strings, or longer than 32"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 503 {object} AddonErrorResponse "The pin store or the add-on owner is unavailable"
// @Router /api/addons/pins/dismissed [put]
func PutDismissedPins(gw *gateway.Gateway, db *gorm.DB, svc *pins.Service, opts ...Option) echo.HandlerFunc {
	return writePins(gw, db, func(ctx context.Context, user string, ids []string, visible map[string]bool) ([]string, error) {
		return svc.Put(ctx, pins.DismissedKey(user), ids, visible)
	}, opts)
}
