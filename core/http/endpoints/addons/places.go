// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// The routes of the place picker: where an add-on may reach the person. They
// are for the host's own UI. No host operation and no model tool maps to them:
// choosing a place is the permission to send there.

// PlaceTestsPerWindow is how many test messages one person may send in
// PlaceTestWindow through one frontend. The counter is per process: with
// several frontends the bound is that many times higher, and the outbox limit
// of each connection still holds.
const (
	PlaceTestsPerWindow = 10
	PlaceTestWindow     = 10 * time.Minute
)

// verificationNear is how long before its end a verification is reported as
// expiring.
const verificationNear = 7 * 24 * time.Hour

// Verification states of the person on one connection, and the state reasons
// that only these routes add.
const (
	verificationNone     = "none"
	verificationOK       = "verified"
	verificationExpiring = "expiring"
	verificationExpired  = "expired"

	placeRemoved  = "removed"
	placeNoAccess = "no_access"
)

// PlaceService is what the place routes need of the connectors.
// *studio.Connectors is one.
type PlaceService interface {
	Places(ctx context.Context, owner string, q studio.PlaceQuery) ([]studio.Place, []studio.PlaceIssue, error)
	OwnerAddonBindings(ctx context.Context, owner string) ([]studio.AddonBinding, error)
	GrantPlace(ctx context.Context, owner, addonID string, in studio.PlaceChoice) (delegations.Delegation, string, error)
	RemovePlace(ctx context.Context, owner, addonID, placeID string) error
	TestPlace(ctx context.Context, owner, addonID string, in studio.PlaceChoice) (studio.PlaceTest, error)
}

// PlaceDeps is what the place routes need.
type PlaceDeps struct {
	Asks  func(ctx context.Context, a contract.Actor, addonID string) (DelegationAsks, bool, error)
	Store delegations.Store
	Owner func(user string) string
	// Places is nil, or returns nil, when connectors are off.
	Places func() PlaceService
	// MayConnect says whether the owner may use connectors now. Nil: yes.
	MayConnect func(ctx context.Context, owner string) bool
	// Inbox puts the test line in the owner's notifications. Nil when this
	// server has none.
	Inbox func(ctx context.Context, owner, addonID, title string) error
}

func (d PlaceDeps) delegation() DelegationDeps {
	return DelegationDeps{Asks: d.Asks, Store: d.Store, Owner: d.Owner}
}

func (d PlaceDeps) service() PlaceService {
	if d.Places == nil {
		return nil
	}
	return d.Places()
}

func (d PlaceDeps) mayConnect(ctx context.Context, owner string) bool {
	return d.MayConnect == nil || d.MayConnect(ctx, owner)
}

// PlaceView is a place that the person can pick.
type PlaceView struct {
	// ID is what a write names the place by. "inbox" is the LocalAI inbox.
	ID string `json:"id" example:"3f9a0c1d2e4b5a6978c1d2e3f4a5b6c7"`
	// Binding is the ID of the connection, empty for the inbox.
	Binding string `json:"binding,omitempty"`
	// Name is the name of the chat, empty when the host knows none.
	Name       string `json:"name"`
	Type       string `json:"type" enums:"channel,group,own,direct,inbox"`
	State      string `json:"state" enums:"ok,unavailable"`
	Reason     string `json:"reason,omitempty" enums:"off,addon_off"`
	Suggested  bool   `json:"suggested"`
	Unverified bool   `json:"unverified"`
	Unknown    bool   `json:"unknown"`
	Granted    bool   `json:"granted"`
}

// PlaceIssueView says why a connection does not show every chat it could.
type PlaceIssueView struct {
	Binding string `json:"binding"`
	Reason  string `json:"reason" enums:"missing_scope,partial_list"`
	Scope   string `json:"scope,omitempty"`
}

// PlaceVerification is the person's own verification on a connection.
type PlaceVerification struct {
	State     string     `json:"state" enums:"none,verified,expiring,expired"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// PlaceBindingView is a connection of the person.
type PlaceBindingView struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind"`
	Enabled      bool              `json:"enabled"`
	Buttons      bool              `json:"buttons"`
	Verification PlaceVerification `json:"verification"`
	// Verified is how many people are verified on the connection now.
	Verified int `json:"verified"`
}

// GrantedPlaceView is a place that the add-on may post to.
type GrantedPlaceView struct {
	Place   string `json:"place"`
	Binding string `json:"binding,omitempty"`
	// ConnectionID and DestinationID are what the add-on passes to
	// connector.notify. DestinationID also names the grant to DELETE.
	ConnectionID  string `json:"connectionId"`
	DestinationID string `json:"destinationId"`
	Name          string `json:"name"`
	Type          string `json:"type,omitempty"`
	State         string `json:"state" enums:"ok,unavailable"`
	Reason        string `json:"reason,omitempty" enums:"off,addon_off,removed,no_access"`
	Unverified    bool   `json:"unverified"`
	Answer        string `json:"answer" enums:"me,verified,everyone"`
	// Receives says that the place gets the messages that name no destination.
	Receives     bool                  `json:"receives"`
	Verification *PlaceVerification    `json:"verification,omitempty"`
	LastDelivery *delegations.Delivery `json:"lastDelivery,omitempty"`
}

// SavedPlace names the grant that a PUT made or changed.
type SavedPlace struct {
	Place         string `json:"place"`
	ConnectionID  string `json:"connectionId"`
	DestinationID string `json:"destinationId"`
}

// SavedChannelView names the place of a channel that was saved for the add-on
// before places existed. The page confirms such a channel by granting that
// place.
type SavedChannelView struct {
	Binding string `json:"binding"`
	Channel string `json:"channel"`
	Place   string `json:"place"`
}

// PlacesResponse is the picker of one add-on.
type PlacesResponse struct {
	Delegation string             `json:"delegation"`
	Places     []PlaceView        `json:"places"`
	Issues     []PlaceIssueView   `json:"issues"`
	Bindings   []PlaceBindingView `json:"bindings"`
	Grants     []GrantedPlaceView `json:"grants"`
	Channels   []SavedChannelView `json:"channels"`
	Saved      *SavedPlace        `json:"saved,omitempty"`
}

// PlaceRequest names a place of the list, or one already granted.
type PlaceRequest struct {
	Place string `json:"place"`
	// Answer says who may answer there, "me" when empty. A test ignores it.
	Answer string `json:"answer,omitempty" enums:"me,verified,everyone"`
	// Receives is set when the person adds the place themselves, not for one
	// that an add-on asked for: it then also gets the messages that name no
	// destination. It is never turned off by a later write.
	Receives bool `json:"receives,omitempty"`
}

func (r PlaceRequest) choice() studio.PlaceChoice {
	return studio.PlaceChoice{PlaceID: r.Place, Answer: r.Answer, Receives: r.Receives}
}

// PlaceTestResponse is how a test message went.
type PlaceTestResponse struct {
	OK bool `json:"ok"`
	// Queued says that the message waits for the limit of the connection.
	Queued bool   `json:"queued"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

// placeCall reads the caller and the add-on of a place route, which must send
// messages. It writes the failure and reports false otherwise.
func placeCall(c echo.Context, deps PlaceDeps, db *gorm.DB, s settings) (user, owner, id string, a contract.Actor, ok bool) {
	user, owner, id, a, asks, ok := delegationCall(c, deps.delegation(), db, s)
	if ok && !slices.Contains(asks.Ops, contract.ConnectorNotifyOp) {
		_ = failure(c, 400, "This add-on does not send messages")
		ok = false
	}
	return user, owner, id, a, ok
}

func notHuman(c echo.Context) error {
	return c.JSON(403, AddonErrorResponse{Error: AddonError{Type: gateway.HostGrantsNotHumanSurface, Code: 403, Message: "This action requires your own browser session"}})
}

// placeFailure answers an error of the service. Another person's connection
// and a missing one read the same.
func placeFailure(c echo.Context, err error) error {
	switch {
	case errors.Is(err, connectors.ErrNotFound):
		return failure(c, 404, "No such place")
	case errors.Is(err, connectors.ErrInvalid):
		return failure(c, 400, err.Error())
	}
	xlog.Warn("add-on places: the request failed", "error", err)
	return failure(c, 503, "Places unavailable")
}

func verificationOf(b connectors.Binding, now time.Time) PlaceVerification {
	var end time.Time
	for _, p := range b.Paired {
		if e := p.At.Add(connectors.PairedTTL); p.Me && e.After(end) {
			end = e
		}
	}
	v := PlaceVerification{State: verificationNone}
	if end.IsZero() {
		return v
	}
	v.ExpiresAt = &end
	switch {
	case !now.Before(end):
		v.State = verificationExpired
	case end.Sub(now) <= verificationNear:
		v.State = verificationExpiring
	default:
		v.State = verificationOK
	}
	return v
}

func verifiedPeople(b connectors.Binding, now time.Time) int {
	n := 0
	for _, p := range b.Paired {
		if now.Before(p.At.Add(connectors.PairedTTL)) {
			n++
		}
	}
	return n
}

// placesView builds the picker of one add-on.
func placesView(c echo.Context, deps PlaceDeps, svc PlaceService, owner, id string, saved *SavedPlace) error {
	ctx := c.Request().Context()
	mayConnect := deps.mayConnect(ctx, owner)
	q := studio.PlaceQuery{AddonID: id, ResourceID: c.QueryParam("resource"), Purposes: c.QueryParams()["purpose"], Refresh: c.QueryParam("refresh") == "true"}
	// A person without connectors has only the inbox, and no platform is asked
	// for them.
	places := []studio.Place{{ID: studio.PlaceInboxID, Type: studio.PlaceInbox, Name: "LocalAI notifications", State: studio.PlaceOK}}
	var issues []studio.PlaceIssue
	var bindings []studio.AddonBinding
	if mayConnect {
		var err error
		if places, issues, err = svc.Places(ctx, owner, q); err != nil {
			return placeFailure(c, err)
		}
		if bindings, err = svc.OwnerAddonBindings(ctx, owner); err != nil {
			return placeFailure(c, err)
		}
	}
	d, _, err := deps.Store.Get(ctx, owner, id)
	if err != nil {
		return placeFailure(c, err)
	}
	last, err := deps.Store.Deliveries(ctx, owner, id)
	if err != nil {
		return placeFailure(c, err)
	}
	now := time.Now()
	out := PlacesResponse{Delegation: d.ID, Places: []PlaceView{}, Issues: []PlaceIssueView{}, Bindings: []PlaceBindingView{}, Grants: []GrantedPlaceView{}, Channels: []SavedChannelView{}, Saved: saved}
	byID := map[string]studio.AddonBinding{}
	for _, ab := range bindings {
		b := ab.Binding
		byID[b.ID] = ab
		out.Bindings = append(out.Bindings, PlaceBindingView{ID: b.ID, Name: b.Name, Kind: b.Kind, Enabled: b.Enabled && ab.Available, Buttons: ab.Buttons, Verification: verificationOf(b, now), Verified: verifiedPeople(b, now)})
	}
	for _, i := range issues {
		out.Issues = append(out.Issues, PlaceIssueView{Binding: i.Binding, Reason: i.Reason, Scope: i.Scope})
	}
	listed := map[string]studio.Place{}
	for _, p := range places {
		listed[p.ID] = p
	}
	for _, conn := range d.Connections() {
		for _, chat := range conn.Channels {
			out.Channels = append(out.Channels, SavedChannelView{Binding: conn.Binding, Channel: chat, Place: studio.PlaceIDOf(conn.Binding, chat)})
		}
	}
	granted := map[string]bool{}
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			g := GrantedPlaceView{Place: studio.PlaceIDOf(conn.Binding, p.Chat), Name: p.Label, State: studio.PlaceOK, Answer: p.Answer, Receives: p.Receives}
			g.ConnectionID, g.DestinationID = d.PlaceSelectors(conn.Binding, p)
			granted[g.Place] = true
			if g.Answer == "" {
				g.Answer = delegations.AnswerMe
			}
			if v, ok := last[g.DestinationID]; ok {
				g.LastDelivery = &v
			}
			place, found := listed[g.Place]
			switch ab, mine := byID[conn.Binding]; {
			case conn.Binding == delegations.InboxPlace:
				g.Name, g.Type = place.Name, studio.PlaceInbox
			default:
				g.Binding, g.Unverified = conn.Binding, true
				switch {
				case !mayConnect:
					g.State, g.Reason = studio.PlaceUnavailable, placeNoAccess
				case !mine:
					g.State, g.Reason = studio.PlaceUnavailable, placeRemoved
				case !ab.Binding.Enabled:
					g.State, g.Reason = studio.PlaceUnavailable, studio.DestinationOff
				case !ab.Available:
					g.State, g.Reason = studio.PlaceUnavailable, studio.DestinationAddonOff
				}
				if found {
					g.Type, g.Unverified = place.Type, place.Unverified
					if g.Name == "" {
						g.Name = place.Name
					}
				}
				if mine {
					v := verificationOf(ab.Binding, now)
					g.Verification = &v
				}
			}
			out.Grants = append(out.Grants, g)
		}
	}
	for _, p := range places {
		out.Places = append(out.Places, PlaceView{ID: p.ID, Binding: p.Binding, Name: p.Name, Type: p.Type, State: p.State, Reason: p.Reason,
			Suggested: p.Suggested, Unverified: p.Unverified, Unknown: p.Unknown, Granted: granted[p.ID]})
	}
	return c.JSON(200, out)
}

// GetPlaces returns the places an add-on can be given and those it has.
// @Summary List the places where an add-on can reach you
// @Description Lists the places of the signed-in person (chats of their own connections and the LocalAI inbox), why a connection shows fewer chats (issues), their connections with their own verification on each, and the places granted to the add-on with who may answer, the IDs the add-on passes to connector.notify and the last delivery, and the place of each channel saved before places existed (channels). The add-on must ask for connector.notify.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Param resource query string false "A resource of the add-on, to suggest a place for it"
// @Param purpose query []string false "Purposes of the messages" collectionFormat(multi)
// @Param refresh query bool false "Ask the platforms for their channels again"
// @Success 200 {object} PlacesResponse "The places and the grants"
// @Failure 400 {object} AddonErrorResponse "The add-on sends no messages"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 404 {object} AddonErrorResponse "No such add-on"
// @Failure 503 {object} AddonErrorResponse "The store, the connectors or the add-on owner is unavailable"
// @Router /api/addons/{id}/places [get]
func GetPlaces(deps PlaceDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		_, owner, id, _, ok := placeCall(c, deps, db, s)
		if !ok {
			return nil
		}
		svc := deps.service()
		if svc == nil {
			return failure(c, 503, "Connectors unavailable")
		}
		return placesView(c, deps, svc, owner, id, nil)
	}
}

// placeWrite reads a write or a test: the person's own browser session, a
// place, and the right to use connectors for a chat.
func placeWrite(c echo.Context, deps PlaceDeps, db *gorm.DB, s settings) (owner, id string, svc PlaceService, req PlaceRequest, ok bool) {
	_, owner, id, a, ok := placeCall(c, deps, db, s)
	if !ok {
		return owner, id, nil, req, false
	}
	switch {
	case !humanSurface(c, s, a, id):
		_ = notHuman(c)
	case decode(c, &req) != nil || req.Place == "":
		_ = failure(c, 400, "A place is expected")
	case deps.service() == nil:
		_ = failure(c, 503, "Connectors unavailable")
	case req.Place != studio.PlaceInboxID && !deps.mayConnect(c.Request().Context(), owner):
		_ = failure(c, 403, "You may not use connections")
	default:
		return owner, id, deps.service(), req, true
	}
	return owner, id, nil, req, false
}

// PutPlace grants a place to an add-on, or changes who may answer there.
// @Summary Let an add-on reach you at a place
// @Description Grants one place of the list (or "inbox") to the add-on, or changes who may answer there (me, verified, everyone). The choice is the permission to send there and nothing else. It needs the person's own browser session (same-origin fetch with X-LocalAI-Confirm equal to the add-on ID): an API key, a bearer token, an MCP session, a tool call or an add-on backend is refused with 403 not_human_surface.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param id path string true "Add-on ID"
// @Param place body PlaceRequest true "The place and who may answer"
// @Success 200 {object} PlacesResponse "The picker after the write; saved names the grant"
// @Failure 400 {object} AddonErrorResponse "Not a place that can be granted, or the add-on sends no messages"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session, or no connectors feature"
// @Failure 404 {object} AddonErrorResponse "No such add-on or place"
// @Failure 503 {object} AddonErrorResponse "The store, the connectors or the add-on owner is unavailable"
// @Router /api/addons/{id}/places [put]
func PutPlace(deps PlaceDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		owner, id, svc, req, ok := placeWrite(c, deps, db, s)
		if !ok {
			return nil
		}
		d, placeID, err := svc.GrantPlace(c.Request().Context(), owner, id, req.choice())
		if err != nil {
			return placeFailure(c, err)
		}
		saved := &SavedPlace{Place: placeID}
		for _, conn := range d.Places() {
			for _, p := range conn.Places {
				if studio.PlaceIDOf(conn.Binding, p.Chat) == placeID {
					saved.ConnectionID, saved.DestinationID = d.PlaceSelectors(conn.Binding, p)
				}
			}
		}
		return placesView(c, deps, svc, owner, id, saved)
	}
}

// DeletePlace takes a place back from an add-on.
// @Summary Take a place back from an add-on
// @Description Removes the grant of one place, named by its destinationId, also from an add-on that no longer sends messages or that the person lost access to. Messages still queued for it are not sent. Removing one that is not granted succeeds. It needs the person's own browser session.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Param destination path string true "destinationId of the grant"
// @Success 200 {object} PlacesResponse "The picker after the removal"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "Not an add-on ID"
// @Failure 503 {object} AddonErrorResponse "The store, the connectors or the add-on owner is unavailable"
// @Router /api/addons/{id}/places/{destination} [delete]
func DeletePlace(deps PlaceDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		// Not placeCall: a person can take a place back from an add-on that
		// no longer sends messages, or that they no longer have.
		privateHeaders(c)
		user, ok := pinUser(c, db)
		if !ok {
			return failure(c, 401, "Authentication required")
		}
		id := c.Param("id")
		if !addonIDParam.MatchString(id) {
			return failure(c, 404, "No such add-on")
		}
		a, err := actor(c, db, s)
		if err != nil {
			return failure(c, 401, "Authentication required")
		}
		if !humanSurface(c, s, a, id) {
			return notHuman(c)
		}
		owner := deps.Owner(user)
		svc := deps.service()
		if svc == nil {
			return failure(c, 503, "Connectors unavailable")
		}
		ctx := c.Request().Context()
		d, _, err := deps.Store.Get(ctx, owner, id)
		if err != nil {
			return placeFailure(c, err)
		}
		if binding, p, found := d.Place(c.Param("destination")); found {
			if err := svc.RemovePlace(ctx, owner, id, studio.PlaceIDOf(binding, p.Chat)); err != nil {
				return placeFailure(c, err)
			}
		}
		return placesView(c, deps, svc, owner, id, nil)
	}
}

// DeleteSavedChannel takes a channel saved before places existed off the
// add-on.
// @Summary Remove a saved channel from an add-on
// @Description Removes one channel that was saved for the add-on before places existed. Removing one that is not saved succeeds. It needs the person's own browser session.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Param binding query string true "Connection ID"
// @Param channel query string true "Channel ID"
// @Success 200 {object} PlacesResponse "The picker after the removal"
// @Failure 400 {object} AddonErrorResponse "No connection or channel named, or the add-on sends no messages"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "No such add-on"
// @Failure 503 {object} AddonErrorResponse "The store, the connectors or the add-on owner is unavailable"
// @Router /api/addons/{id}/places/channels [delete]
func DeleteSavedChannel(deps PlaceDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		_, owner, id, a, ok := placeCall(c, deps, db, s)
		if !ok {
			return nil
		}
		if !humanSurface(c, s, a, id) {
			return notHuman(c)
		}
		svc := deps.service()
		if svc == nil {
			return failure(c, 503, "Connectors unavailable")
		}
		binding, channel := c.QueryParam("binding"), c.QueryParam("channel")
		if binding == "" || channel == "" {
			return failure(c, 400, "A connection and a channel are expected")
		}
		if err := deps.Store.RemoveChannel(c.Request().Context(), owner, id, binding, channel, time.Now()); err != nil {
			return placeFailure(c, err)
		}
		return placesView(c, deps, svc, owner, id, nil)
	}
}

// placeTests counts the test messages of each person in the window.
type placeTests struct {
	mu   sync.Mutex
	sent map[string][]time.Time
}

// allow counts one test of owner, or says how long to wait.
func (t *placeTests) allow(owner string, now time.Time) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sent == nil {
		t.sent = map[string][]time.Time{}
	}
	for k, list := range t.sent {
		list = slices.DeleteFunc(list, func(at time.Time) bool { return now.Sub(at) >= PlaceTestWindow })
		if len(list) == 0 {
			delete(t.sent, k)
		} else {
			t.sent[k] = list
		}
	}
	if list := t.sent[owner]; len(list) >= PlaceTestsPerWindow {
		return PlaceTestWindow - now.Sub(list[0]), false
	}
	t.sent[owner] = append(t.sent[owner], now)
	return 0, true
}

// hostLanguage is the first language of the request that the host speaks.
func hostLanguage(accept string) string {
	for part := range strings.SplitSeq(accept, ",") {
		tag, _, _ := strings.Cut(part, ";")
		if lang, ok := hostmsg.Normalize(tag); ok {
			return lang
		}
	}
	return hostmsg.English
}

// testInbox puts the test line in the person's notifications and keeps the
// result when the inbox is granted to the add-on.
func testInbox(c echo.Context, deps PlaceDeps, owner, id string) (studio.PlaceTest, error) {
	ctx := c.Request().Context()
	out := studio.PlaceTest{Delivery: delegations.Delivery{At: time.Now(), OK: true}}
	title := hostmsg.Voice{Lang: hostLanguage(c.Request().Header.Get("Accept-Language"))}.T("addon_place.test")
	err := errors.New("this server has no notification center")
	if deps.Inbox != nil {
		err = deps.Inbox(ctx, owner, id, title)
	}
	if err != nil {
		xlog.Warn("add-on places: the test notification was not added", "error", err)
		out.OK, out.Reason = false, "failed"
	}
	d, _, err := deps.Store.Get(ctx, owner, id)
	if err != nil {
		return out, err
	}
	for _, conn := range d.Places() {
		if conn.Binding == delegations.InboxPlace && len(conn.Places) > 0 {
			_, destination := d.PlaceSelectors(conn.Binding, conn.Places[0])
			if err := deps.Store.RecordDelivery(ctx, owner, id, destination, out.Delivery); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// TestPlace sends the test line of the host to a place.
// @Summary Send yourself a test message at a place
// @Description Sends one fixed line, written by the host, to a place of the signed-in person, which need not be granted to the add-on, and says why it failed when it did. It grants nothing. It needs the person's own browser session and is limited to 10 in 10 minutes per person on each frontend.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param id path string true "Add-on ID"
// @Param place body PlaceRequest true "The place"
// @Success 200 {object} PlaceTestResponse "How the message went"
// @Failure 400 {object} AddonErrorResponse "Not a place that can take a message"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session, or no connectors feature"
// @Failure 404 {object} AddonErrorResponse "No such add-on or place"
// @Failure 429 {object} AddonErrorResponse "Too many tests; Retry-After says when"
// @Failure 503 {object} AddonErrorResponse "The store, the connectors or the add-on owner is unavailable"
// @Router /api/addons/{id}/places/test [post]
func TestPlace(deps PlaceDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	tests := &placeTests{}
	return func(c echo.Context) error {
		owner, id, svc, req, ok := placeWrite(c, deps, db, s)
		if !ok {
			return nil
		}
		if wait, ok := tests.allow(owner, time.Now()); !ok {
			c.Response().Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
			return failure(c, 429, "Too many test messages; try again later")
		}
		var (
			got studio.PlaceTest
			err error
		)
		if req.Place == studio.PlaceInboxID {
			got, err = testInbox(c, deps, owner, id)
		} else {
			got, err = svc.TestPlace(c.Request().Context(), owner, id, req.choice())
		}
		if err != nil {
			return placeFailure(c, err)
		}
		return c.JSON(200, PlaceTestResponse{OK: got.OK, Queued: got.Queued, Reason: got.Reason, Error: got.Error})
	}
}
