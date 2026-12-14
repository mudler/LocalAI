// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// ReminderConnection is a connection that reminders go to.
type ReminderConnection struct {
	Kind string `json:"kind" example:"telegram"`
	Name string `json:"name" example:"My bot"`
}

// ReminderResponse is the caller's reminders for one resource of an add-on.
type ReminderResponse struct {
	// Saved says that the host reminds the caller. Without it the other
	// choices are the ones a first save would start from.
	Saved bool `json:"saved"`
	// Dismissed says that the caller does not want to be asked again.
	Dismissed bool `json:"dismissed"`
	// AtTime reminds at the time of a thing.
	AtTime bool `json:"atTime"`
	// LeadMinutes also reminds this long ahead, 0 for not.
	LeadMinutes int `json:"leadMinutes" example:"30"`
	// Summary sends a daily list at SummaryAt ("HH:MM").
	Summary   bool   `json:"summary"`
	SummaryAt string `json:"summaryAt" example:"08:00"`
	// Inbox and Connections are where reminders reach the caller now, as
	// chosen with the delegation routes.
	Inbox       bool                 `json:"inbox"`
	Connections []ReminderConnection `json:"connections"`
}

// ReminderRequest saves the caller's reminders, or dismisses the question
// (dismissed, with nothing else).
type ReminderRequest struct {
	Dismissed   bool   `json:"dismissed,omitempty"`
	AtTime      bool   `json:"atTime,omitempty"`
	LeadMinutes int    `json:"leadMinutes,omitempty" example:"30"`
	Summary     bool   `json:"summary,omitempty"`
	SummaryAt   string `json:"summaryAt,omitempty" example:"08:00"`
	// Zone is the caller's IANA time zone.
	Zone     string `json:"zone,omitempty" example:"Europe/Rome"`
	Language string `json:"language,omitempty" example:"en"`
}

// ReminderTestResponse says what a test message reached.
type ReminderTestResponse struct {
	Inbox       bool `json:"inbox"`
	Connections int  `json:"connections" example:"1"`
}

// ReminderDeps is what the reminder routes need.
type ReminderDeps struct {
	// Asks returns what the add-on asks for, and whether the caller can see
	// the add-on.
	Asks func(ctx context.Context, a contract.Actor, addonID string) (DelegationAsks, bool, error)
	// Resources lists the resources of the add-on that the caller may use.
	Resources func(ctx context.Context, a contract.Actor, addonID string) (gateway.ResourceList, error)
	// Store keeps the settings; nil when it cannot be opened.
	Store reminders.Store
	// Owner maps the signed-in user to the owner name of the settings.
	Owner func(user string) string
	// Consent is where the person lets the add-on remind them.
	Consent func(ctx context.Context, owner, addonID string) (reminders.Consent, error)
	// Bindings lists the connections of an owner.
	Bindings func(ctx context.Context, owner string) ([]DelegationBindingOption, error)
	// Withdraw removes the notices of a person about one resource.
	Withdraw func(ctx context.Context, s reminders.Setting) error
	// Test sends the caller a test message through the add-on owner.
	Test func(ctx context.Context, a contract.Actor, addonID, resource string) (gateway.ReminderTestResult, error)
}

const (
	maxLeadMinutes   = 10080
	defaultSummaryAt = "08:00"
)

var (
	summaryTime  = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	languageCode = regexp.MustCompile(`^([A-Za-z]{2,8}(-[A-Za-z0-9]{1,8}){0,3})?$`)
)

// reminderTarget is the one setting a request may act on: the caller's own,
// for a resource the caller can see.
type reminderTarget struct {
	owner, addon string
	resource     gateway.ResourceInfo
	actor        contract.Actor
}

// reminderCall resolves the target of a reminder route. It writes the failure
// and reports false when the route cannot go on. A write also needs the
// person's own browser session.
func reminderCall(c echo.Context, deps ReminderDeps, db *gorm.DB, s settings, write bool) (reminderTarget, bool) {
	t, ok := reminderCaller(c, deps, db, s, write)
	return t, ok && reminderResource(c, deps, &t)
}

// reminderCaller is the part of reminderCall about the person and the request.
func reminderCaller(c echo.Context, deps ReminderDeps, db *gorm.DB, s settings, write bool) (t reminderTarget, ok bool) {
	privateHeaders(c)
	user, ok := pinUser(c, db)
	if !ok {
		_ = failure(c, 401, "Authentication required")
		return t, false
	}
	t.addon = c.Param("id")
	if !addonIDParam.MatchString(t.addon) {
		_ = failure(c, 404, "No such add-on")
		return t, false
	}
	a, err := actor(c, db, s)
	if err != nil {
		_ = failure(c, 401, "Authentication required")
		return t, false
	}
	t.actor, t.owner = a, deps.Owner(user)
	if write && !humanSurface(c, s, a, t.addon) {
		_ = c.JSON(403, AddonErrorResponse{Error: AddonError{Type: gateway.HostGrantsNotHumanSurface, Code: 403, Message: "This action requires your own browser session"}})
		return t, false
	}
	if deps.Store == nil || deps.Resources == nil {
		_ = failure(c, 503, "Reminders unavailable")
		return t, false
	}
	return t, true
}

// reminderResource is the part of reminderCall about the add-on and the
// resource: the add-on must report things to remind and the caller must see
// the resource now.
func reminderResource(c echo.Context, deps ReminderDeps, t *reminderTarget) bool {
	ctx := c.Request().Context()
	asks, found, err := deps.Asks(ctx, t.actor, t.addon)
	if err != nil {
		_ = failure(c, 503, "Add-ons unavailable")
		return false
	}
	if !found || !asks.Reminders {
		_ = failure(c, 404, "No such add-on")
		return false
	}
	list, err := deps.Resources(ctx, t.actor, t.addon)
	if err != nil && gateway.StatusFor(err) != 403 {
		_ = failure(c, 503, "Add-ons unavailable")
		return false
	}
	i := slices.IndexFunc(list.Resources, func(r gateway.ResourceInfo) bool { return r.ID == c.Param("resource") })
	if err != nil || i < 0 {
		// Somebody else's resource and a missing one read the same.
		_ = failure(c, 404, "No such resource")
		return false
	}
	t.resource = list.Resources[i]
	return true
}

func reminderView(c echo.Context, deps ReminderDeps, t reminderTarget) error {
	ctx := c.Request().Context()
	s, _, err := deps.Store.Setting(ctx, t.owner, t.addon, t.resource.ID)
	if err != nil {
		return failure(c, 503, "Reminders unavailable")
	}
	out := ReminderResponse{Saved: s.Saved, Dismissed: s.Dismissed, AtTime: true, SummaryAt: defaultSummaryAt,
		Connections: []ReminderConnection{}}
	if s.Saved {
		out.AtTime, out.LeadMinutes, out.Summary, out.SummaryAt = s.AtTime, s.LeadMinutes, s.Summary, s.SummaryAt
	}
	consent, err := deps.Consent(ctx, t.owner, t.addon)
	if err != nil {
		return failure(c, 503, "Delegations unavailable")
	}
	out.Inbox = consent.Inbox
	if len(consent.Chats) > 0 && deps.Bindings != nil {
		list, err := deps.Bindings(ctx, t.owner)
		if err != nil {
			return failure(c, 503, "Connections unavailable")
		}
		for _, b := range list {
			if slices.Contains(consent.Chats, b.ID) {
				out.Connections = append(out.Connections, ReminderConnection{Kind: b.Kind, Name: b.Name})
			}
		}
	}
	return c.JSON(200, out)
}

// GetReminders returns the caller's reminders for one resource.
// @Summary Read your reminders for a resource of an add-on
// @Description Returns the signed-in person's own reminder setting for a resource that they can see (any role), and where reminders reach them now: the inbox and the connections they chose for the add-on. Without a saved setting the choices are the defaults (at the time on, no lead, summary off at 08:00). An add-on whose events name nobody to remind, and a resource that the caller cannot see, are 404.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Param resource path string true "Resource ID"
// @Success 200 {object} ReminderResponse "The caller's reminders"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 404 {object} AddonErrorResponse "No such add-on or resource"
// @Failure 503 {object} AddonErrorResponse "The store or the add-on owner is unavailable"
// @Router /api/addons/{id}/reminders/{resource} [get]
func GetReminders(deps ReminderDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		t, ok := reminderCall(c, deps, db, s, false)
		if !ok {
			return nil
		}
		return reminderView(c, deps, t)
	}
}

// PutReminders saves or dismisses the caller's reminders for one resource.
// @Summary Save or dismiss your reminders for a resource of an add-on
// @Description Saves the signed-in person's own reminder setting for a resource that they can see: atTime, leadMinutes (0 to 10080), summary, summaryAt (HH:MM, 08:00 when empty), zone (an IANA time zone, required) and language. With {"dismissed": true} and nothing else the reminders are turned off, the question is not asked again and the notices about the resource leave the inbox. Where reminders arrive is chosen with the delegation routes. The write needs the person's own browser session (same-origin fetch with X-LocalAI-Confirm equal to the add-on ID).
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param id path string true "Add-on ID"
// @Param resource path string true "Resource ID"
// @Param setting body ReminderRequest true "The setting"
// @Success 200 {object} ReminderResponse "The caller's reminders after the write"
// @Failure 400 {object} AddonErrorResponse "A value out of range"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "No such add-on or resource"
// @Failure 503 {object} AddonErrorResponse "The store, the inbox or the add-on owner is unavailable"
// @Router /api/addons/{id}/reminders/{resource} [put]
func PutReminders(deps ReminderDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		t, ok := reminderCaller(c, deps, db, s, true)
		if !ok {
			return nil
		}
		var req ReminderRequest
		if err := decode(c, &req); err != nil {
			return failure(c, 400, "A reminder setting is expected")
		}
		ctx := c.Request().Context()
		// Turning off one's own stored setting needs neither the add-on nor
		// the resource list, which is bounded: it reveals nothing new.
		stored := false
		if req.Dismissed || (!req.AtTime && req.LeadMinutes == 0 && !req.Summary) {
			was, found, err := deps.Store.Setting(ctx, t.owner, t.addon, c.Param("resource"))
			if err != nil {
				return failure(c, 503, "Reminders unavailable")
			}
			if stored = found; stored {
				t.resource = gateway.ResourceInfo{ID: was.Resource}
			}
		}
		if !stored && !reminderResource(c, deps, &t) {
			return nil
		}
		set := reminders.Setting{User: t.owner, Addon: t.addon, Resource: t.resource.ID,
			ResourceName: t.resource.Name, SavedAt: time.Now()}
		if req.Dismissed {
			if req != (ReminderRequest{Dismissed: true}) {
				return failure(c, 400, "Dismissed takes no other field")
			}
			set.Dismissed = true
		} else {
			if refusal := checkReminders(&req); refusal != "" {
				return failure(c, 400, refusal)
			}
			set.Saved, set.AtTime, set.LeadMinutes, set.Summary = true, req.AtTime, req.LeadMinutes, req.Summary
			set.SummaryAt, set.Zone, set.Language = req.SummaryAt, req.Zone, req.Language
		}
		if set.ResourceName == "" {
			// Nothing was listed, or without a name: keep the last.
			was, _, err := deps.Store.Setting(ctx, t.owner, t.addon, t.resource.ID)
			if err != nil {
				return failure(c, 503, "Reminders unavailable")
			}
			set.ResourceName = was.ResourceName
		}
		if err := deps.Store.PutSetting(ctx, set); err != nil {
			return failure(c, 503, "Reminders unavailable")
		}
		// Off is stored first, so that no later pass sends. The runner removes
		// what a pass under way still adds.
		if set.Dismissed && deps.Withdraw != nil {
			if err := deps.Withdraw(ctx, set); err != nil {
				xlog.Warn("add-on reminders: notices not removed", "addon", t.addon, "error", err)
				return failure(c, 503, "The notices could not be removed; try again")
			}
		}
		return reminderView(c, deps, t)
	}
}

// checkReminders checks the values of a save and fills the default hour. It
// returns what is wrong, or "".
func checkReminders(req *ReminderRequest) string {
	if req.LeadMinutes < 0 || req.LeadMinutes > maxLeadMinutes {
		return "leadMinutes is 0 to " + strconv.Itoa(maxLeadMinutes)
	}
	if req.SummaryAt == "" {
		req.SummaryAt = defaultSummaryAt
	}
	if !summaryTime.MatchString(req.SummaryAt) {
		return "summaryAt is a time as HH:MM"
	}
	// "Local" would be the zone of the server, not of the person.
	if req.Zone == "" || req.Zone == "Local" || len(req.Zone) > 64 {
		return "zone is an IANA time zone"
	}
	if _, err := time.LoadLocation(req.Zone); err != nil {
		return "zone is an IANA time zone"
	}
	if !languageCode.MatchString(req.Language) {
		return "language is a language tag"
	}
	return ""
}

// TestReminders sends the caller a test message.
// @Summary Send yourself a test reminder
// @Description Sends a message that carries no thing's title or detail to the inbox and the connections where the signed-in person lets the add-on remind them, and says what it reached. It needs a saved setting for the resource (409 otherwise), the person's own browser session, and is limited to 5 an hour per person. The add-on owner sends it; a frontend forwards the request.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Param resource path string true "Resource ID"
// @Success 200 {object} ReminderTestResponse "What the message reached"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "No such add-on or resource"
// @Failure 409 {object} AddonErrorResponse "No saved reminders for the resource"
// @Failure 429 {object} AddonErrorResponse "Too many tests; Retry-After says when"
// @Failure 503 {object} AddonErrorResponse "The store or the add-on owner is unavailable"
// @Router /api/addons/{id}/reminders/{resource}/test [post]
func TestReminders(deps ReminderDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		t, ok := reminderCall(c, deps, db, s, true)
		if !ok {
			return nil
		}
		if deps.Test == nil {
			return failure(c, 503, "Reminders unavailable")
		}
		person := t.actor
		if s.mode == auth.AddonModeLocalOwner && db != nil {
			// The setting is the account's, so the owner must know who asks.
			// It checks this credential; without one it refuses.
			if named, err := auth.AddonActor(c); err == nil {
				person = named
			}
		}
		out, err := deps.Test(c.Request().Context(), person, t.addon, t.resource.ID)
		switch {
		case err != nil:
			return failure(c, 503, "The test message could not be sent")
		case out.NotSaved:
			return failure(c, 409, "Save your reminders first")
		case out.RetryAfterSeconds > 0:
			c.Response().Header().Set("Retry-After", strconv.Itoa(out.RetryAfterSeconds))
			return failure(c, 429, "Too many test messages; try again later")
		}
		return c.JSON(200, ReminderTestResponse{Inbox: out.Inbox, Connections: out.Connections})
	}
}
