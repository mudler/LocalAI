package studio

import (
	"context"
	"fmt"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

func (h *Handlers) triggerHost(c echo.Context) (*studiosvc.Triggers, bool) {
	return feature(c, h.svc.Triggers(), func(c echo.Context) error { return failTrigger(c, studiosvc.ErrTriggersOff) })
}

func utcPtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func runOut(host *studiosvc.Triggers, user string, r triggers.Run) schema.ChatsTriggerRun {
	file := r.File
	if file != "" {
		file = host.RelPath(user, file)
	}
	return schema.ChatsTriggerRun{ID: r.ID, Status: string(r.Status), Reason: r.Reason, ChatID: r.ChatID, File: file,
		Due: r.Due.UTC(), Started: utcPtr(r.Started), Ended: utcPtr(r.Ended), Tokens: r.Tokens}
}

// runOutWaiting is runOut with the place of a run that waits for a free run of
// the trigger's agent.
func runOutWaiting(ctx context.Context, host *studiosvc.Triggers, user string, r triggers.Run) schema.ChatsTriggerRun {
	out := runOut(host, user, r)
	if r.Status == triggers.StatusRunning && r.ChatID != "" {
		out.Waiting = waitOut(host.RunWait(ctx, user, r.ChatID))
	}
	return out
}

// costRuns is how many recent runs the average cost of a trigger reads.
const costRuns = 10

func triggerOut(ctx context.Context, host *studiosvc.Triggers, t triggers.Trigger, withLast bool) schema.ChatsTrigger {
	out := schema.ChatsTrigger{ID: t.ID, Name: t.Name, Prompt: t.Prompt, Kind: string(t.Kind), Schedule: t.Schedule, TimeZone: t.TZ,
		Folder: host.RelFolder(t), QuietSeconds: int(t.Quiet / time.Second), DailyCap: host.DailyCapOf(t), RunLimit: runLimitOut(t.RunLimit), EffectiveRunLimit: host.RunLimitText(t), Enabled: t.Enabled,
		AgentID: t.AgentID, Model: t.Model, SourceChatID: t.SourceChatID, Summary: host.Summary(t),
		Plan: schema.ChatsTriggerPlan{Reads: t.Reads, Writes: t.Writes, Widget: t.Widget},
		Cost: schema.ChatsTriggerCost{EstimatedTokens: t.EstTokens, MaxRunsPerDay: host.MaxRunsPerDay(t), Remote: host.RemoteModel(t.Model)},
		Acts: t.Acts}
	av := host.ActsView(ctx, t)
	out.ActsHeld, out.ReadOnly, out.ReadOnlyWhy = av.Held, av.ReadOnly, av.Why
	if t.Route.Auto {
		out.Binding = t.Route.Binding
	}
	d := host.DeliveryOf(ctx, t)
	out.Delivery = schema.ChatsTriggerDelivery{Target: d.Target, ChannelLabel: d.ChannelLabel, ConnectionName: d.ConnectionName, InThread: d.InThread, Mode: d.Mode,
		ChannelRef: d.ChannelRef, ChatRef: d.ChatRef, ConnectionID: d.ConnectionID, ConnectionKind: d.ConnectionKind,
		ConnectionKindTitle: d.ConnectionKindTitle, ConnectionAddon: d.ConnectionAddon, State: d.State}
	if t.Kind == triggers.KindEvent {
		out.Source, out.EventType, out.Matches = t.Source, t.EventType, t.Matches
		if !t.Proposed {
			out.HookPath = hookPath(t.ID)
		}
	}
	out.Watch = watchRuleOut(t.Watch)
	out.Conditions, out.Setup = t.Conditions, t.Setup
	for _, f := range t.Fields {
		out.Fields = append(out.Fields, schema.ChatsDataField{Path: f.Path, Type: string(f.Type), Required: f.Required})
	}
	if t.Kind == triggers.KindFile || t.Kind == triggers.KindEvent {
		out.MinGapSeconds = int(t.GapOrDefault() / time.Second)
	}
	if next, ok := host.NextRun(t); ok {
		out.NextRun = utcPtr(next)
	}
	if withLast {
		if runs, err := host.TriggerRuns(ctx, t.Owner, t.ID, costRuns); err == nil && len(runs) > 0 {
			r := runOut(host, t.Owner, runs[0])
			out.LastRun = &r
			sum := 0
			for _, run := range runs {
				if run.Status == triggers.StatusDone && out.LastDone == nil {
					out.LastDone = utcPtr(run.Ended)
				}
				if run.Status.Final() && run.Tokens > 0 {
					sum += run.Tokens
					out.Cost.Runs++
				}
			}
			if out.Cost.Runs > 0 {
				out.Cost.AverageTokens = sum / out.Cost.Runs
			}
		}
	}
	return out
}

// hookPath is the path of the public hook of an event trigger, as the router
// registers it. The page adds the address of the server.
func hookPath(id string) string { return "/api/chats/triggers/" + id + "/hook" }

func triggerIn(req schema.ChatsTriggerWrite) (studiosvc.TriggerInput, error) {
	runLimit, err := studiosvc.ParseRunLimit(req.RunLimit)
	if err != nil {
		return studiosvc.TriggerInput{}, fmt.Errorf("%w: %v", studiosvc.ErrBadTrigger, err)
	}
	in := studiosvc.TriggerInput{Name: req.Name, Prompt: req.Prompt, Kind: triggers.Kind(req.Kind), Schedule: req.Schedule, TZ: req.TimeZone,
		Folder: req.Folder, Quiet: time.Duration(req.QuietSeconds) * time.Second, DailyCap: req.DailyCap, RunLimit: runLimit,
		AgentID: req.AgentID, Model: req.Model, SourceChatID: req.SourceChatID, Enabled: req.Enabled,
		Source: req.Source, EventType: req.EventType, Matches: req.Matches, Watch: watchRuleIn(req.Watch),
		Conditions: req.Conditions, Setup: req.Setup, Secret: req.Secret}
	if req.Fields != nil {
		in.Fields = make([]triggers.DataField, len(req.Fields))
		for i, f := range req.Fields {
			in.Fields[i] = triggers.DataField{Field: fields.Field{Path: f.Path, Type: fields.Type(f.Type)}, Required: f.Required}
		}
	}
	in.MinGap, in.EstTokens = time.Duration(req.MinGapSeconds)*time.Second, req.EstimatedTokens
	if req.Acts != nil {
		in.Acts = req.Acts
	}
	if req.Plan != nil {
		in.Reads, in.Writes, in.Widget = req.Plan.Reads, req.Plan.Writes, req.Plan.Widget
	}
	for _, c := range req.Clear {
		if !slices.Contains([]string{studiosvc.ClearReads, studiosvc.ClearWrites, studiosvc.ClearWidget, studiosvc.ClearMinGap}, c) {
			return in, fmt.Errorf("%w: clear takes reads, writes, widget and min_gap_seconds, not %q", studiosvc.ErrBadTrigger, c)
		}
	}
	in.Clear = req.Clear
	if d := req.Delivery; d != nil {
		in.Delivery = &studiosvc.DeliveryPatch{Target: d.Target, Mode: d.Mode, Channel: d.Channel, Connection: d.Connection}
	}
	return in, nil
}

var triggerRules = []errRule{
	fixed(http.StatusServiceUnavailable, typeServerError, "the add-ons cannot be checked now; try again later", gateway.ErrUnavailable),
	fixed(http.StatusNotFound, typeNotFound, "trigger not found", triggers.ErrNotFound),
	fixed(http.StatusConflict, typeConflict, "the reminder changed meanwhile; try again", triggers.ErrConflict),
	verbatim(http.StatusBadRequest, typeInvalid, studiosvc.ErrBadTrigger.Error()+": ", studiosvc.ErrBadTrigger),
	verbatim(http.StatusConflict, typeConflict, "", studiosvc.ErrTooManyTriggers, studiosvc.ErrTooManyProposals),
	verbatim(http.StatusConflict, typeConflict, "studio: ", studiosvc.ErrTooManyChanges, studiosvc.ErrChangeStale),
	sentinelText(http.StatusConflict, typeConflict, studiosvc.ErrCannotUndo),
	verbatim(http.StatusConflict, typeConflict, "studio: ", studiosvc.ErrProposalAnswered, studiosvc.ErrProposalExpired),
	verbatim(http.StatusConflict, typeTriggersOff, "", studiosvc.ErrTriggersOff),
	fixed(http.StatusServiceUnavailable, typeServerError, "the server is shutting down", studiosvc.ErrTriggersClosed),
	fixed(http.StatusConflict, typeConflict, "this event needs a connection and cannot be described yet", studiosvc.ErrDescribeUnavailable),
	fixed(http.StatusServiceUnavailable, typeServerError, "the add-on did not answer", studiosvc.ErrAddonUnavailable, gateway.ErrUnavailable),
}

// failTrigger maps the errors of the trigger service.
func failTrigger(c echo.Context, err error) error { return mapErr(c, err, triggerRules, failFor) }

// ListTriggers lists the triggers.
// @Summary List your triggers.
// @Description A trigger starts a chat as you, by itself, on a schedule or when a file arrives in a folder of your files. Each run is an ordinary chat, marked with its trigger, that you can open and undo.
// @Tags chats
// @Success 200 {object} schema.ChatsTriggerList "Your triggers, sorted by name"
// @Router /api/chats/triggers [get]
func (h *Handlers) ListTriggers(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	list, err := host.ListTriggers(c.Request().Context(), userID(c))
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsTriggerList{Triggers: make([]schema.ChatsTrigger, 0, len(list))}
	for _, t := range list {
		out.Triggers = append(out.Triggers, triggerOut(c.Request().Context(), host, t, true))
	}
	return c.JSON(http.StatusOK, out)
}

// CreateTrigger creates a trigger.
// @Summary Create a trigger.
// @Description kind is schedule (schedule: "daily 08:00", "weekdays 09:30", "weekly mon,thu 09:30", "monthly 15 08:00", "once 2026-12-24 18:00" or five cron fields; time_zone: an IANA name), file (folder: a path inside your files) or event (source: the sender name; event_type and matches narrow the events it takes). It runs nothing for the time before it was saved. At most 50 triggers. The response to an event trigger has secret, the key that signs its events: it is shown here and when you rotate it, and never again. hook_path is where the events go. delivery sets where the runs report (the Inbox when left out): a channel of one of your connections, from GET /api/chats/triggers/destinations.
// @Tags chats
// @Param request body schema.ChatsTriggerWrite true "the trigger"
// @Success 201 {object} schema.ChatsTriggerCreated "The trigger, with its secret when it is an event trigger"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/triggers [post]
func (h *Handlers) CreateTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsTriggerWrite
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
	}
	in, err := triggerIn(req)
	if err != nil {
		return failTrigger(c, err)
	}
	t, err := host.CreateTrigger(c.Request().Context(), userID(c), in)
	if err != nil {
		return failTrigger(c, err)
	}
	if t.Secret != "" {
		c.Response().Header().Set("Cache-Control", "no-store")
	}
	out := schema.ChatsTriggerCreated{ChatsTrigger: triggerOut(c.Request().Context(), host, t, false), Secret: t.Secret}
	return c.JSON(http.StatusCreated, out)
}

// TriggerDestinations lists where a trigger can report.
// @Summary List where a trigger can report.
// @Description Your messaging connections, with the channels you approved for each one that can receive the report of a trigger now. Pass agent_id, the agent the trigger runs as, because the permission to write in channels can depend on it. Pass trigger, the id of the trigger you edit, to mark the channel it reports to now (current); a trigger that a chat of a messaging app proposed lists only its own connection, with from_chat set. Use an id from here in delivery on POST or PUT /api/chats/triggers. No credential or sender is listed.
// @Tags chats
// @Param agent_id query string false "the agent the trigger runs as"
// @Param trigger query string false "the id of the trigger you edit"
// @Success 200 {object} schema.ChatsTriggerDestinations "Your connections as places for reports"
// @Failure 404 {object} schema.ErrorResponse "No such trigger"
// @Router /api/chats/triggers/destinations [get]
func (h *Handlers) TriggerDestinations(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	d, err := host.Destinations(c.Request().Context(), userID(c), c.QueryParam("agent_id"), c.QueryParam("trigger"))
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsTriggerDestinations{Connections: make([]schema.ChatsTriggerDestination, 0, len(d.Connections)), FromChat: d.FromChat, ConnectorsOff: d.ConnectorsOff}
	for _, x := range d.Connections {
		row := schema.ChatsTriggerDestination{ID: x.ID, Kind: x.Kind, KindTitle: x.KindTitle, Addon: x.Addon, Name: x.Name, Enabled: x.Enabled,
			CanReceiveReports: x.CanReceiveReports, TalkbackAllowed: x.TalkbackAllowed, Reason: x.Reason,
			Channels: make([]schema.ChatsTriggerDestinationChannel, 0, len(x.Channels))}
		for _, ch := range x.Channels {
			row.Channels = append(row.Channels, schema.ChatsTriggerDestinationChannel{ID: ch.ID, Label: ch.Label, Current: ch.Current})
		}
		out.Connections = append(out.Connections, row)
	}
	return c.JSON(http.StatusOK, out)
}

// RotateTriggerSecret makes a new secret for an event trigger.
// @Summary Make a new secret for an event trigger.
// @Description Returns the new secret once. The old secret stops working at once, so update the sender before the next event. Send {"secret": "..."} (16 to 255 printable characters) to use a secret from the sender. 400 when the trigger is not an event trigger.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Param request body schema.ChatsTriggerSecretWrite false "a secret from the sender"
// @Success 200 {object} schema.ChatsTriggerSecret "The new secret"
// @Failure 400 {object} schema.ErrorResponse "The trigger is not an event trigger"
// @Failure 404 {object} schema.ErrorResponse "No such trigger"
// @Router /api/chats/triggers/{id}/secret [post]
func (h *Handlers) RotateTriggerSecret(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsTriggerSecretWrite
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&req); err != nil {
			return fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
		}
	}
	secret, err := host.RotateSecret(c.Request().Context(), userID(c), c.Param("id"), req.Secret)
	if err != nil {
		return failTrigger(c, err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, schema.ChatsTriggerSecret{Secret: secret})
}

// GetTrigger reads a trigger.
// @Summary Read a trigger.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 200 {object} schema.ChatsTrigger "The trigger"
// @Router /api/chats/triggers/{id} [get]
func (h *Handlers) GetTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	t, err := host.GetTrigger(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, triggerOut(c.Request().Context(), host, t, true))
}

// UpdateTrigger replaces a trigger.
// @Summary Replace a trigger.
// @Description The body replaces every field, except delivery: leave it out to keep where the trigger reports, or send it to move the reports (target inbox clears a channel). A new place is checked as on create; the same place with another mode is not checked again. A change of when it runs, or switching it on, means it runs nothing for the time before the change.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Param request body schema.ChatsTriggerWrite true "the trigger"
// @Success 200 {object} schema.ChatsTrigger "The trigger"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/triggers/{id} [put]
func (h *Handlers) UpdateTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsTriggerWrite
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
	}
	in, err := triggerIn(req)
	if err != nil {
		return failTrigger(c, err)
	}
	t, err := host.UpdateTrigger(c.Request().Context(), userID(c), c.Param("id"), in)
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, triggerOut(c.Request().Context(), host, t, true))
}

// DeleteTrigger deletes a trigger.
// @Summary Delete a trigger.
// @Description Its queued runs are dropped and a running run is stopped. The chats it made stay.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 204 "Deleted"
// @Router /api/chats/triggers/{id} [delete]
func (h *Handlers) DeleteTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if err := host.DeleteTrigger(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (h *Handlers) setEnabled(c echo.Context, on bool) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	t, err := host.SetTriggerEnabled(c.Request().Context(), userID(c), c.Param("id"), on)
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, triggerOut(c.Request().Context(), host, t, true))
}

// EnableTrigger switches a trigger on.
// @Summary Switch a trigger on.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 200 {object} schema.ChatsTrigger "The trigger"
// @Router /api/chats/triggers/{id}/enable [post]
func (h *Handlers) EnableTrigger(c echo.Context) error { return h.setEnabled(c, true) }

// DisableTrigger switches a trigger off.
// @Summary Switch a trigger off.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 200 {object} schema.ChatsTrigger "The trigger"
// @Router /api/chats/triggers/{id}/disable [post]
func (h *Handlers) DisableTrigger(c echo.Context) error { return h.setEnabled(c, false) }

// RunTrigger starts a run now.
// @Summary Run a trigger now.
// @Description Starts a run at once, whether the trigger is on or not. The run is skipped, with its reason, when the trigger has a run going. On a cluster the run may start a few seconds later.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 202 {object} schema.ChatsTriggerRun "The run"
// @Router /api/chats/triggers/{id}/run [post]
func (h *Handlers) RunTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	run, err := host.RunTrigger(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusAccepted, runOut(host, userID(c), run))
}

// TriggerRuns lists the runs of a trigger.
// @Summary List the runs of a trigger.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Param limit query int false "most runs to return (default 20, at most 200)"
// @Success 200 {object} schema.ChatsTriggerRunList "Newest first"
// @Router /api/chats/triggers/{id}/runs [get]
func (h *Handlers) TriggerRuns(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	runs, err := host.TriggerRuns(c.Request().Context(), userID(c), c.Param("id"), intParam(c, "limit", 20, 200))
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsTriggerRunList{Runs: make([]schema.ChatsTriggerRun, 0, len(runs))}
	for _, r := range runs {
		out.Runs = append(out.Runs, runOutWaiting(c.Request().Context(), host, userID(c), r))
	}
	return c.JSON(http.StatusOK, out)
}

// PreviewTrigger shows the next times of a schedule.
// @Summary Preview a schedule.
// @Description Returns the next times a schedule text runs in a time zone, and the schedule in plain words. A bad text is a 400 with the reason.
// @Tags chats
// @Param when query string true "the schedule text"
// @Param tz query string false "an IANA time zone name (default UTC)"
// @Param n query int false "how many times (default 3, at most 10)"
// @Success 200 {object} schema.ChatsTriggerPreview "The next times"
// @Router /api/chats/triggers/preview [get]
func (h *Handlers) PreviewTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	times, err := host.PreviewTrigger(c.QueryParam("when"), c.QueryParam("tz"), intParam(c, "n", 3, 10))
	if err != nil {
		return failTrigger(c, err)
	}
	sch, _ := triggers.ParseSchedule(c.QueryParam("when"))
	out := schema.ChatsTriggerPreview{Times: make([]time.Time, len(times)), Summary: sch.String()}
	for i, t := range times {
		out.Times[i] = t.UTC()
	}
	return c.JSON(http.StatusOK, out)
}

// ListTriggerProposals lists the proposals that wait for an answer.
// @Summary List trigger proposals.
// @Description A model in a chat can propose a trigger. A proposal is not active and runs nothing; confirm it to turn it into a trigger that is on. The chat shows it as a tool line with a card of kind trigger_proposal whose id is the proposal's id, and a trigger_proposed event announces it.
// @Tags chats
// @Param chat query string false "only the proposals made in this chat"
// @Success 200 {object} schema.ChatsTriggerList "The proposals"
// @Router /api/chats/triggers/proposals [get]
func (h *Handlers) ListTriggerProposals(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	list, err := host.Proposals(c.Request().Context(), userID(c))
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsTriggerList{Triggers: make([]schema.ChatsTrigger, 0, len(list))}
	chat := c.QueryParam("chat")
	for _, t := range list {
		if chat != "" && t.SourceChatID != chat {
			continue
		}
		out.Triggers = append(out.Triggers, triggerOut(c.Request().Context(), host, t, false))
	}
	return c.JSON(http.StatusOK, out)
}

// ConfirmTriggerProposal confirms a proposal.
// @Summary Confirm a trigger proposal.
// @Description Turns the proposal into a trigger that is on. time_zone is used when the proposal names none. For an event trigger the response has secret, the key that signs its events: it is shown here and when you rotate it, and never again; hook_path is where the events go.
// @Tags chats
// @Param id path string true "the proposal's id"
// @Param request body schema.ChatsTriggerConfirm false "the time zone of the person confirming"
// @Success 200 {object} schema.ChatsTriggerCreated "The trigger, with its secret when it is an event trigger"
// @Router /api/chats/triggers/proposals/{id}/confirm [post]
func (h *Handlers) ConfirmTriggerProposal(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsTriggerConfirm
	_ = c.Bind(&req)
	t, err := host.ConfirmProposal(c.Request().Context(), userID(c), c.Param("id"), req.TimeZone)
	if err != nil {
		return failTrigger(c, err)
	}
	if t.Secret != "" {
		c.Response().Header().Set("Cache-Control", "no-store")
	}
	return c.JSON(http.StatusOK, schema.ChatsTriggerCreated{ChatsTrigger: triggerOut(c.Request().Context(), host, t, true), Secret: t.Secret})
}

// EditTriggerProposal changes a proposal.
// @Summary Edit a trigger proposal.
// @Description The body replaces every field of the proposal, as for a trigger. The proposal stays a proposal: it is not active until you confirm it.
// @Tags chats
// @Param id path string true "the proposal's id"
// @Param request body schema.ChatsTriggerWrite true "the new fields"
// @Success 200 {object} schema.ChatsTrigger "The proposal"
// @Router /api/chats/triggers/proposals/{id} [put]
func (h *Handlers) EditTriggerProposal(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsTriggerWrite
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
	}
	in, err := triggerIn(req)
	if err != nil {
		return failTrigger(c, err)
	}
	t, err := host.EditProposal(c.Request().Context(), userID(c), c.Param("id"), in)
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, triggerOut(c.Request().Context(), host, t, true))
}

// DismissTriggerProposal declines a proposal.
// @Summary Dismiss a trigger proposal.
// @Description The proposal stays as a declined record (GET .../proposals/{id}) that .../reopen restores.
// @Tags chats
// @Param id path string true "the proposal's id"
// @Success 204 "Dismissed"
// @Router /api/chats/triggers/proposals/{id} [delete]
func (h *Handlers) DismissTriggerProposal(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if err := host.DismissProposal(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func proposalOut(ctx context.Context, host *studiosvc.Triggers, v studiosvc.ProposalView) schema.ChatsTriggerProposal {
	return schema.ChatsTriggerProposal{State: string(v.State), Trigger: triggerOut(ctx, host, v.Trigger, false),
		AnsweredAt: utcPtr(v.At), CanUndo: v.CanUndo, UndoBlocked: v.UndoBlocked}
}

// GetTriggerProposal reads a proposal and what became of it.
// @Summary Read a trigger proposal and its answer.
// @Description Answers the state of a proposal the chat made: pending, accepted (the trigger is the one that accepting made, with the same id), declined or undone. The answer is kept on the server, so the chat shows the same receipt after a reload and on every frontend. 404 once the trigger was removed on the Triggers page.
// @Tags chats
// @Param id path string true "the proposal's id"
// @Success 200 {object} schema.ChatsTriggerProposal "The proposal"
// @Router /api/chats/triggers/proposals/{id} [get]
func (h *Handlers) GetTriggerProposal(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	v, err := host.ProposalStatus(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, proposalOut(c.Request().Context(), host, v))
}

// UndoTriggerProposal takes back an accepted proposal.
// @Summary Undo an accepted trigger proposal.
// @Description Switches the trigger that accepting made off and removes it from the Triggers page; the proposal stays as an undone record that can be reopened. 409 when the trigger already ran or was edited or switched since (the message says so), or when the proposal is not accepted.
// @Tags chats
// @Param id path string true "the proposal's id"
// @Success 200 {object} schema.ChatsTriggerProposal "The proposal, now undone"
// @Router /api/chats/triggers/proposals/{id}/undo [post]
func (h *Handlers) UndoTriggerProposal(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if _, err := host.UndoProposal(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return h.GetTriggerProposal(c)
}

// ReopenTriggerProposal makes a declined or undone proposal wait again.
// @Summary Restore a declined or undone trigger proposal.
// @Tags chats
// @Param id path string true "the proposal's id"
// @Success 200 {object} schema.ChatsTriggerProposal "The proposal, waiting again"
// @Router /api/chats/triggers/proposals/{id}/reopen [post]
func (h *Handlers) ReopenTriggerProposal(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if _, err := host.ReopenProposal(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return h.GetTriggerProposal(c)
}

func changeOut(ctx context.Context, host *studiosvc.Triggers, v studiosvc.ChangeView) schema.ChatsTriggerChange {
	out := schema.ChatsTriggerChange{ID: v.ID, Op: v.Op, State: string(v.State), TriggerID: v.Target,
		Before: triggerOut(ctx, host, v.Before, false), Fields: v.Fields, AnsweredAt: utcPtr(v.At),
		Stale: v.Stale, CanUndo: v.CanUndo, UndoBlocked: v.UndoBlocked}
	if out.Fields == nil {
		out.Fields = []string{}
	}
	if v.HasAfter {
		a := triggerOut(ctx, host, v.After, false)
		out.After = &a
	}
	if v.LastRun != nil {
		r := runOut(host, v.Before.Owner, *v.LastRun)
		out.LastRun = &r
	}
	if rc := v.Reminder; rc != nil {
		out.Reminder = &schema.ChatsReminderChange{WatchID: rc.WatchID, WatchName: rc.WatchName, WatchZone: rc.WatchZone, Title: rc.Title}
		if rc.Before != nil {
			b := reminderOut(*rc.Before)
			out.Reminder.Before = &b
		}
		if rc.After != nil {
			a := reminderOut(*rc.After)
			out.Reminder.After = &a
		}
	}
	return out
}

// GetTriggerChange reads a change of a trigger and what became of it.
// @Summary Read a trigger change and its answer.
// @Description A model in a chat can ask to edit, pause, resume or delete one of your triggers (update_trigger, delete_trigger). An edit or a delete waits for you; a pause or a resume applies at once. The chat carries the change as a tool card of kind trigger_change whose id is the change's id. The answer is kept on the server, so the card says the same after a reload and on every frontend. 404 once the change is no longer kept (a week after its answer).
// @Tags chats
// @Param id path string true "the change's id"
// @Success 200 {object} schema.ChatsTriggerChange "The change"
// @Router /api/chats/triggers/changes/{id} [get]
func (h *Handlers) GetTriggerChange(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	v, err := host.ChangeStatus(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, changeOut(c.Request().Context(), host, v))
}

// ApplyTriggerChange applies a pending change.
// @Summary Apply a trigger change.
// @Description Makes the edit or deletes the trigger. 409 when the trigger was changed or removed since the change was asked for, or when the change was answered already.
// @Tags chats
// @Param id path string true "the change's id"
// @Success 200 {object} schema.ChatsTriggerChange "The change, now applied"
// @Failure 409 {object} schema.ErrorResponse "The trigger changed since, or the change was answered"
// @Router /api/chats/triggers/changes/{id}/apply [post]
func (h *Handlers) ApplyTriggerChange(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if _, err := host.ApplyChange(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return h.GetTriggerChange(c)
}

// DismissTriggerChange declines a pending change.
// @Summary Dismiss a trigger change.
// @Description The trigger stays as it is. The answer is kept, so the card shows it.
// @Tags chats
// @Param id path string true "the change's id"
// @Success 204 "Dismissed"
// @Router /api/chats/triggers/changes/{id} [delete]
func (h *Handlers) DismissTriggerChange(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if err := host.DismissChange(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// UndoTriggerChange takes back an applied change.
// @Summary Undo a trigger change.
// @Description Puts the trigger back as it was before the change, for a day after it applied: an edit, a pause or a resume is reverted, and a deleted trigger is restored with its id (its run history is not). 409 when the time is over, the trigger was changed since (the message says so), or you have as many triggers as you may.
// @Tags chats
// @Param id path string true "the change's id"
// @Success 200 {object} schema.ChatsTriggerChange "The change, now undone"
// @Failure 409 {object} schema.ErrorResponse "The change cannot be undone"
// @Router /api/chats/triggers/changes/{id}/undo [post]
func (h *Handlers) UndoTriggerChange(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if _, err := host.UndoChange(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return h.GetTriggerChange(c)
}

// runLimitOut is a run limit as the text of the API: empty for the default.
func runLimitOut(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return triggers.ShortDuration(d)
}
