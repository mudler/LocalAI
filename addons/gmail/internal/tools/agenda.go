// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/addons/internal/googleapi"
	"github.com/mudler/LocalAI/addons/internal/writeflow"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/argutil"
)

const (
	ToolListEvents     = "list-calendar-events"
	ToolListTasks      = "list-tasks"
	ToolListTaskLists  = "list-task-lists"
	ToolCreateTaskList = "create-task-list"
	ToolCreateEvent    = "create-calendar-event"
	ToolUpdateEvent    = "update-calendar-event"
	ToolDeleteEvent    = "delete-calendar-event"
	ToolCreateTask     = "create-task"
	ToolCompleteTask   = "complete-task"
	ToolUpdateTask     = "update-task"
	ToolDeleteTask     = "delete-task"
	ToolReopenTask     = "reopen-task"

	ScopeCalendarRead  = "https://www.googleapis.com/auth/calendar.events.readonly"
	ScopeCalendarWrite = "https://www.googleapis.com/auth/calendar.events"
	ScopeTasksRead     = "https://www.googleapis.com/auth/tasks.readonly"
	ScopeTasksWrite    = "https://www.googleapis.com/auth/tasks"
)

const eventsPath = "/calendar/v3/calendars/primary/events"
const tasksPath = "/tasks/v1/lists/@default/tasks"

type agendaArgs struct {
	Label         string   `json:"label"`
	Cursor        string   `json:"cursor,omitempty"`
	PageSize      int      `json:"pageSize,omitempty"`
	TimeMin       string   `json:"timeMin,omitempty"`
	TimeMax       string   `json:"timeMax,omitempty"`
	Title         string   `json:"title,omitempty"`
	Description   string   `json:"description,omitempty"`
	Start         string   `json:"start,omitempty"`
	End           string   `json:"end,omitempty"`
	Location      string   `json:"location,omitempty"`
	Due           string   `json:"due,omitempty"`
	TaskID        string   `json:"taskId,omitempty"`
	TaskListID    string   `json:"taskListId,omitempty"`
	EventID       string   `json:"eventId,omitempty"`
	Attendees     []string `json:"attendees,omitempty"`
	SendUpdates   string   `json:"sendUpdates,omitempty"`
	ShowHidden    bool     `json:"showHidden,omitempty"`
	ShowCompleted bool     `json:"showCompleted,omitempty"`
}

func isAgendaWrite(tool string) bool {
	switch tool {
	case ToolCreateEvent, ToolUpdateEvent, ToolDeleteEvent, ToolCreateTaskList, ToolCreateTask, ToolCompleteTask, ToolUpdateTask, ToolDeleteTask, ToolReopenTask:
		return true
	}
	return false
}

func isEventTool(tool string) bool {
	return tool == ToolListEvents || tool == ToolCreateEvent || tool == ToolUpdateEvent || tool == ToolDeleteEvent
}

func taskPath(listID string) string {
	if listID == "" {
		return tasksPath
	}
	return "/tasks/v1/lists/" + argutil.IDPath(listID) + "/tasks"
}

func (c *call) agendaAccess(label, tool string, write bool) error {
	if err := c.checkLabel(label); err != nil {
		return err
	}
	if !c.wholeMailbox() {
		return bad("calendar and tasks require the ALL connection scope")
	}
	readScope, writeScope := ScopeTasksRead, ScopeTasksWrite
	if isEventTool(tool) {
		readScope, writeScope = ScopeCalendarRead, ScopeCalendarWrite
	}
	if !c.granted(writeScope) && (write || !c.granted(readScope)) {
		return bad("reconnect and allow the Calendar or Tasks scope")
	}
	return nil
}

func parseTime(name, value string, required bool) (time.Time, error) {
	if value == "" && !required {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, bad("%s needs an RFC3339 time with timezone", name)
	}
	return t, nil
}

// calendarRange accepts either two dates (exclusive end) or two timestamps.
func calendarRange(start, end string) (string, error) {
	if len(start) == len("2006-01-02") && len(end) == len("2006-01-02") {
		a, errA := time.Parse("2006-01-02", start)
		b, errB := time.Parse("2006-01-02", end)
		if errA != nil || errB != nil {
			return "", bad("start and end need valid dates")
		}
		if !a.Before(b) {
			return "", bad("end date must be after start date")
		}
		return "date", nil
	}
	a, err := parseTime("start", start, true)
	if err != nil {
		return "", err
	}
	b, err := parseTime("end", end, true)
	if err != nil {
		return "", err
	}
	if !a.Before(b) {
		return "", bad("start must be before end")
	}
	return "dateTime", nil
}

func (c *call) listAgenda(tool string, raw map[string]json.RawMessage) (any, error) {
	var a agendaArgs
	if err := argutil.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.agendaAccess(a.Label, tool, false); err != nil {
		return nil, err
	}
	if err := argutil.CheckCursor(a.Cursor); err != nil {
		return nil, err
	}
	if a.PageSize < 0 || a.PageSize > MaxEntries {
		return nil, bad("pageSize must be between 1 and 50")
	}
	q := url.Values{"maxResults": {strconv.Itoa(pageSizeOr(a.PageSize))}}
	if a.Cursor != "" {
		q.Set("pageToken", a.Cursor)
	}
	if a.TaskListID != "" {
		if err := checkID("taskListId", a.TaskListID); err != nil {
			return nil, err
		}
	}
	api, path := c.r.Tasks, taskPath(a.TaskListID)
	if tool == ToolListEvents {
		start, err := parseTime("timeMin", a.TimeMin, false)
		if err != nil {
			return nil, err
		}
		end, err := parseTime("timeMax", a.TimeMax, false)
		if err != nil {
			return nil, err
		}
		if !start.IsZero() && !end.IsZero() && !start.Before(end) {
			return nil, bad("timeMin must be before timeMax")
		}
		if a.TimeMin != "" {
			q.Set("timeMin", a.TimeMin)
		}
		if a.TimeMax != "" {
			q.Set("timeMax", a.TimeMax)
		}
		q.Set("singleEvents", "true")
		q.Set("orderBy", "startTime")
		api, path = c.r.Calendar, eventsPath
	} else if tool == ToolListTaskLists {
		path = "/tasks/v1/users/@me/lists"
	} else if a.TimeMin != "" || a.TimeMax != "" {
		return nil, bad("time filters are only for calendar events")
	} else {
		if a.ShowCompleted || a.ShowHidden {
			q.Set("showCompleted", "true")
		}
		if a.ShowHidden {
			q.Set("showHidden", "true")
		}
	}
	var result struct {
		Items         []json.RawMessage `json:"items"`
		NextPageToken string            `json:"nextPageToken"`
	}
	if err := api.GetJSON(c.ctx, c.token, path, q, &result); err != nil {
		return nil, err
	}
	return map[string]any{"items": result.Items, "nextCursor": result.NextPageToken}, nil
}

func (r *Runtime) prepareAgenda(ctx context.Context, env contract.Envelope) (*agendaSession, error) {
	tool, raw, err := argutil.SplitArgs(env.Request.Arguments)
	if err != nil || !isAgendaWrite(tool) {
		return nil, bad("unknown tool")
	}
	c := r.newCall(ctx, env)
	if c.token == "" {
		return nil, bad("no access token for this call")
	}
	var a agendaArgs
	if err := argutil.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	allowed := map[string][]string{
		ToolCreateEvent:    {"label", "title", "description", "start", "end", "location", "attendees", "sendUpdates"},
		ToolUpdateEvent:    {"label", "eventId", "title", "description", "start", "end", "location", "attendees", "sendUpdates"},
		ToolDeleteEvent:    {"label", "eventId", "sendUpdates"},
		ToolCreateTaskList: {"label", "title"},
		ToolCreateTask:     {"label", "taskListId", "title", "description", "due"},
		ToolUpdateTask:     {"label", "taskListId", "taskId", "title", "description", "due"},
		ToolDeleteTask:     {"label", "taskListId", "taskId"},
		ToolCompleteTask:   {"label", "taskListId", "taskId"},
		ToolReopenTask:     {"label", "taskListId", "taskId"},
	}
	for k := range raw {
		found := false
		for _, name := range allowed[tool] {
			if k == name {
				found = true
				break
			}
		}
		if !found {
			return nil, bad("field is not allowed for this tool")
		}
	}
	if err := c.agendaAccess(a.Label, tool, true); err != nil {
		return nil, err
	}
	present := func(k string) bool { _, ok := raw[k]; return ok }
	if a.TaskListID != "" {
		if err := checkID("taskListId", a.TaskListID); err != nil {
			return nil, err
		}
	}
	if tool == ToolCompleteTask || tool == ToolUpdateTask || tool == ToolDeleteTask || tool == ToolReopenTask {
		if err := checkID("taskId", a.TaskID); err != nil {
			return nil, err
		}
	}
	if tool == ToolUpdateEvent || tool == ToolDeleteEvent {
		if err := checkID("eventId", a.EventID); err != nil {
			return nil, err
		}
	}
	if tool == ToolCreateEvent || tool == ToolCreateTask || tool == ToolCreateTaskList || ((tool == ToolUpdateEvent || tool == ToolUpdateTask) && present("title")) {
		if err := argutil.CheckLine("title", a.Title, 200, true); err != nil {
			return nil, err
		}
		if strings.Contains(a.Title, c.token) {
			return nil, bad("title looks like a secret")
		}
	}
	if tool == ToolCreateEvent || tool == ToolCreateTask || tool == ToolUpdateEvent || tool == ToolUpdateTask {
		if len(a.Description) > 4000 || !argutil.Plain(a.Description) || strings.Contains(a.Description, c.token) {
			return nil, bad("description is not valid text")
		}
		if tool == ToolCreateEvent || (tool == ToolUpdateEvent && (present("start") || present("end"))) {
			if _, err := calendarRange(a.Start, a.End); err != nil {
				return nil, err
			}
		} else if tool == ToolCreateTask || tool == ToolUpdateTask {
			if _, err := parseTime("due", a.Due, false); err != nil {
				return nil, err
			}
		}
	}
	if isEventTool(tool) {
		if len(a.Location) > 1024 || !argutil.Plain(a.Location) || strings.Contains(a.Location, c.token) {
			return nil, bad("location is not valid text")
		}
		if a.SendUpdates != "" && a.SendUpdates != "all" && a.SendUpdates != "none" {
			return nil, bad("sendUpdates must be all or none")
		}
		if err := checkRecipients(a.Attendees, nil, false); err != nil {
			return nil, err
		}
	}
	if tool == ToolUpdateEvent && !present("title") && !present("description") && !present("start") && !present("end") && !present("location") && !present("attendees") {
		return nil, bad("no event changes were provided")
	}
	if tool == ToolUpdateTask && !present("title") && !present("description") && !present("due") {
		return nil, bad("no task changes were provided")
	}
	for _, k := range []string{"title", "description", "start", "end", "location", "due", "attendees"} {
		if v, ok := raw[k]; ok && string(v) == "null" {
			return nil, bad("null is not a valid field value")
		}
	}
	return &agendaSession{c: c, tool: tool, args: a, raw: raw}, nil
}

type agendaSession struct {
	c    *call
	tool string
	args agendaArgs
	raw  map[string]json.RawMessage
	etag string
	task struct {
		Title  string `json:"title"`
		Status string `json:"status"`
		Etag   string `json:"etag"`
	}
	event struct {
		Summary   string `json:"summary"`
		Etag      string `json:"etag"`
		Location  string `json:"location"`
		Attendees []struct {
			Email string `json:"email"`
		} `json:"attendees"`
		AttendeesOmitted bool `json:"attendeesOmitted"`
		Start            struct {
			DateTime string `json:"dateTime"`
			Date     string `json:"date"`
		} `json:"start"`
		End struct {
			DateTime string `json:"dateTime"`
			Date     string `json:"date"`
		} `json:"end"`
	}
}

func (s *agendaSession) Inspect() (uint64, error) {
	if s.tool == ToolCompleteTask || s.tool == ToolUpdateTask || s.tool == ToolDeleteTask || s.tool == ToolReopenTask {
		err := s.c.r.Tasks.GetJSON(s.c.ctx, s.c.token, taskPath(s.args.TaskListID)+"/"+argutil.IDPath(s.args.TaskID), nil, &s.task)
		if err != nil {
			return 0, err
		}
		if s.task.Etag == "" {
			return 0, bad("task has no revision and cannot be safely changed")
		}
		s.etag = s.task.Etag
	}
	if s.tool == ToolUpdateEvent || s.tool == ToolDeleteEvent {
		if err := s.c.r.Calendar.GetJSON(s.c.ctx, s.c.token, eventsPath+"/"+argutil.IDPath(s.args.EventID), nil, &s.event); err != nil {
			return 0, err
		}
		if s.event.Etag == "" {
			return 0, bad("event has no revision and cannot be safely changed")
		}
		if s.event.AttendeesOmitted {
			return 0, bad("event has an incomplete attendee list")
		}
		s.etag = s.event.Etag
	}
	data, err := json.Marshal(s.args)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(s.raw)
	if err != nil {
		return 0, err
	}
	return argutil.Sum64(s.tool, string(data), string(raw), s.etag, s.task.Title, s.task.Status), nil
}

func (*agendaSession) InspectFailed(bool, error) (map[string]any, bool) { return nil, false }
func (*agendaSession) Resume(started bool) (map[string]any, bool, error) {
	if started {
		return nil, false, errors.New("an earlier attempt may have succeeded; check Calendar or Tasks before retrying")
	}
	return nil, false, nil
}

func (s *agendaSession) Send() (map[string]any, error) {
	var out struct {
		ID string `json:"id"`
	}
	attendees := make([]map[string]string, 0, len(s.args.Attendees))
	for _, email := range s.args.Attendees {
		attendees = append(attendees, map[string]string{"email": email})
	}
	query := url.Values{}
	if isEventTool(s.tool) {
		updates := s.args.SendUpdates
		if updates == "" {
			updates = "none"
		}
		query.Set("sendUpdates", updates)
	}
	switch s.tool {
	case ToolCreateEvent:
		dateField, err := calendarRange(s.args.Start, s.args.End)
		if err != nil {
			return nil, err
		}
		body := map[string]any{"summary": s.args.Title, "description": s.args.Description,
			"start": map[string]string{dateField: s.args.Start}, "end": map[string]string{dateField: s.args.End}}
		if _, ok := s.raw["location"]; ok {
			body["location"] = s.args.Location
		}
		if _, ok := s.raw["attendees"]; ok {
			body["attendees"] = attendees
		}
		err = s.c.r.Calendar.SendJSON(s.c.ctx, http.MethodPost, s.c.token, eventsPath, query, body, &out)
		return map[string]any{"eventId": out.ID}, err
	case ToolCreateTaskList:
		err := s.c.r.Tasks.SendJSON(s.c.ctx, http.MethodPost, s.c.token, "/tasks/v1/users/@me/lists", nil, map[string]string{"title": s.args.Title}, &out)
		if err == nil && out.ID == "" {
			return nil, errors.New("created task list response has no ID; check Tasks before retrying")
		}
		return map[string]any{"taskListId": out.ID}, err
	case ToolCreateTask:
		body := map[string]any{"title": s.args.Title, "notes": s.args.Description}
		if s.args.Due != "" {
			body["due"] = s.args.Due
		}
		err := s.c.r.Tasks.SendJSON(s.c.ctx, http.MethodPost, s.c.token, taskPath(s.args.TaskListID), nil, body, &out)
		return map[string]any{"taskId": out.ID}, err
	case ToolUpdateEvent, ToolDeleteEvent, ToolUpdateTask, ToolDeleteTask, ToolCompleteTask, ToolReopenTask:
		body := map[string]any{}
		put := func(key, target string, value any) {
			if _, ok := s.raw[key]; ok {
				body[target] = value
			}
		}
		path, api := taskPath(s.args.TaskListID)+"/"+argutil.IDPath(s.args.TaskID), s.c.r.Tasks
		method := http.MethodPatch
		switch s.tool {
		case ToolUpdateEvent:
			path, api = eventsPath+"/"+argutil.IDPath(s.args.EventID), s.c.r.Calendar
			put("title", "summary", s.args.Title)
			put("description", "description", s.args.Description)
			if _, ok := s.raw["start"]; ok {
				dateField, err := calendarRange(s.args.Start, s.args.End)
				if err != nil {
					return nil, err
				}
				otherField := "date"
				if dateField == "date" {
					otherField = "dateTime"
				}
				body["start"] = map[string]any{dateField: s.args.Start, otherField: nil}
				body["end"] = map[string]any{dateField: s.args.End, otherField: nil}
			}
			put("location", "location", s.args.Location)
			put("attendees", "attendees", attendees)
		case ToolDeleteEvent:
			path, api, method = eventsPath+"/"+argutil.IDPath(s.args.EventID), s.c.r.Calendar, http.MethodDelete
		case ToolUpdateTask:
			put("title", "title", s.args.Title)
			put("description", "notes", s.args.Description)
			var due any = s.args.Due
			if s.args.Due == "" {
				due = nil
			}
			put("due", "due", due)
		case ToolDeleteTask:
			method = http.MethodDelete
		case ToolCompleteTask:
			body["status"] = "completed"
		case ToolReopenTask:
			body["status"] = "needsAction"
			body["completed"] = nil
		}
		var raw []byte
		var err error
		if method != http.MethodDelete {
			raw, err = json.Marshal(body)
			if err != nil {
				return nil, err
			}
		}
		err = api.Send(s.c.ctx, s.c.token, googleapi.Request{Method: method, Path: path, Query: query,
			Header: http.Header{"If-Match": {s.etag}}, Body: raw, ContentType: "application/json"}, nil)
		if isEventTool(s.tool) {
			result := map[string]any{"eventId": s.args.EventID}
			if method == http.MethodDelete {
				result["deleted"] = true
			}
			return result, err
		}
		result := map[string]any{"taskId": s.args.TaskID}
		switch s.tool {
		case ToolDeleteTask:
			result["deleted"] = true
		case ToolCompleteTask:
			result["completed"] = true
		case ToolReopenTask:
			result["completed"] = false
		}
		return result, err
	}
	return nil, bad("unknown tool")
}

func (r *Runtime) previewAgenda(ctx context.Context, env contract.Envelope) (contract.Preview, error) {
	s, err := r.prepareAgenda(ctx, env)
	if err != nil {
		return contract.Preview{}, err
	}
	rev, err := s.Inspect()
	if err != nil {
		return contract.Preview{}, r.Translate(err)
	}
	sample := map[string]any{"action": s.tool, "title": s.args.Title, "start": s.args.Start, "end": s.args.End, "due": s.args.Due, "taskId": s.args.TaskID, "taskListId": s.args.TaskListID, "eventId": s.args.EventID}
	if s.tool == ToolCompleteTask || s.tool == ToolUpdateTask || s.tool == ToolDeleteTask || s.tool == ToolReopenTask {
		sample["title"], _ = argutil.Runes(s.task.Title, 200)
		sample["status"] = s.task.Status
	}
	if s.tool == ToolUpdateEvent || s.tool == ToolDeleteEvent {
		sample["title"], _ = argutil.Runes(s.event.Summary, 200)
		sample["currentStart"] = s.event.Start.DateTime
		if s.event.Start.DateTime == "" {
			sample["currentStart"] = s.event.Start.Date
		}
		sample["currentEnd"] = s.event.End.DateTime
		if s.event.End.DateTime == "" {
			sample["currentEnd"] = s.event.End.Date
		}
		if len(s.event.Attendees) > MaxRecipients {
			return contract.Preview{}, bad("event has too many attendees to preview")
		}
		emails := make([]string, 0, len(s.event.Attendees))
		for _, attendee := range s.event.Attendees {
			emails = append(emails, attendee.Email)
		}
		sample["currentAttendees"] = emails
		if _, ok := s.raw["location"]; ok {
			sample["currentLocation"] = s.event.Location
		}
	}
	summary := argutil.PlainJSON(map[string]any{"count": 1, "sample": sample})
	if len(summary) > 3<<10 {
		return contract.Preview{}, bad("the preview is too large")
	}
	return contract.Preview{OperationID: env.Request.OperationID, Revision: contract.Revision{Schema: 1, Data: rev},
		ExpiresAt: r.Time().Add(24 * time.Hour), Summary: summary}, nil
}

func (r *Runtime) applyAgenda(ctx context.Context, env contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	return r.Runtime.Apply(env.Request.OperationID, rev, func() (writeflow.Session, error) {
		return r.prepareAgenda(ctx, env)
	})
}
