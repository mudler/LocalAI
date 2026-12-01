// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/addons/internal/googleapi"
	"github.com/mudler/LocalAI/addons/internal/writeflow"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/argutil"
)

const (
	ToolListEvents   = "list-calendar-events"
	ToolListTasks    = "list-tasks"
	ToolCreateEvent  = "create-calendar-event"
	ToolCreateTask   = "create-task"
	ToolCompleteTask = "complete-task"
	ToolSetAssignees = "set-agenda-assignees"

	ScopeCalendarRead  = "https://www.googleapis.com/auth/calendar.events.readonly"
	ScopeCalendarWrite = "https://www.googleapis.com/auth/calendar.events"
	ScopeTasksRead     = "https://www.googleapis.com/auth/tasks.readonly"
	ScopeTasksWrite    = "https://www.googleapis.com/auth/tasks"
)

const eventsPath = "/calendar/v3/calendars/primary/events"
const tasksPath = "/tasks/v1/lists/@default/tasks"

type agendaArgs struct {
	Label              string   `json:"label"`
	Cursor             string   `json:"cursor,omitempty"`
	PageSize           int      `json:"pageSize,omitempty"`
	TimeMin            string   `json:"timeMin,omitempty"`
	TimeMax            string   `json:"timeMax,omitempty"`
	Title              string   `json:"title,omitempty"`
	Description        string   `json:"description,omitempty"`
	Start              string   `json:"start,omitempty"`
	End                string   `json:"end,omitempty"`
	Due                string   `json:"due,omitempty"`
	TaskID             string   `json:"taskId,omitempty"`
	ItemType           string   `json:"itemType,omitempty"`
	ItemID             string   `json:"itemId,omitempty"`
	Principals         []string `json:"principals,omitempty"`
	Principal          string   `json:"principal,omitempty"`
	IncludeAssignments bool     `json:"includeAssignments,omitempty"`
}

func isAgendaWrite(tool string) bool {
	return tool == ToolCreateEvent || tool == ToolCreateTask || tool == ToolCompleteTask || tool == ToolSetAssignees
}

func (c *call) agendaAccess(label, tool string, write bool) error {
	if err := c.checkLabel(label); err != nil {
		return err
	}
	if !c.wholeMailbox() {
		return bad("calendar and tasks require the ALL connection scope")
	}
	readScope, writeScope := ScopeTasksRead, ScopeTasksWrite
	if tool == ToolListEvents || tool == ToolCreateEvent {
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
	api, path := c.r.Tasks, tasksPath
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
	} else if a.TimeMin != "" || a.TimeMax != "" {
		return nil, bad("time filters are only for calendar events")
	}
	var result struct {
		Items         []json.RawMessage `json:"items"`
		NextPageToken string            `json:"nextPageToken"`
	}
	if err := api.GetJSON(c.ctx, c.token, path, q, &result); err != nil {
		return nil, err
	}
	if a.IncludeAssignments || a.Principal != "" {
		account, err := c.account()
		if err != nil {
			return nil, err
		}
		store, err := c.r.teams()
		if err != nil {
			return nil, err
		}
		if a.Principal != "" {
			if err := c.checkMembers(account, []string{a.Principal}); err != nil {
				return nil, err
			}
		}
		kind := "task"
		if tool == ToolListEvents {
			kind = "event"
		}
		items := make([]json.RawMessage, 0, len(result.Items))
		for _, raw := range result.Items {
			var item map[string]json.RawMessage
			if err := json.Unmarshal(raw, &item); err != nil {
				return nil, err
			}
			if item == nil {
				return nil, errors.New("Google returned an invalid item")
			}
			var id string
			if err := json.Unmarshal(item["id"], &id); err != nil || id == "" {
				return nil, errors.New("Google returned an item without an ID")
			}
			assigned, err := store.Assignments(c.ctx, account, kind, id)
			if err != nil {
				return nil, err
			}
			if a.Principal != "" && !slices.Contains(assigned, a.Principal) {
				continue
			}
			item["assignedPrincipals"], err = json.Marshal(assigned)
			if err != nil {
				return nil, err
			}
			b, err := json.Marshal(item)
			if err != nil {
				return nil, err
			}
			items = append(items, b)
		}
		result.Items = items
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
	accessTool := tool
	if tool == ToolSetAssignees {
		switch a.ItemType {
		case "task":
			accessTool = ToolCreateTask
		case "event":
			accessTool = ToolCreateEvent
		default:
			return nil, bad("itemType must be task or event")
		}
		if err := checkID("itemId", a.ItemID); err != nil {
			return nil, err
		}
		if _, ok := raw["principals"]; !ok || a.Principals == nil {
			return nil, bad("principals is required")
		}
	}
	if err := c.agendaAccess(a.Label, accessTool, true); err != nil {
		return nil, err
	}
	if tool == ToolCompleteTask && len(a.Principals) != 0 {
		return nil, bad("complete task does not set team members")
	}
	if tool == ToolSetAssignees {
		// Its target is checked by Inspect.
	} else if tool == ToolCompleteTask {
		if err := checkID("taskId", a.TaskID); err != nil {
			return nil, err
		}
	} else {
		if err := argutil.CheckLine("title", a.Title, 200, true); err != nil {
			return nil, err
		}
		if strings.Contains(a.Title, c.token) {
			return nil, bad("title looks like a secret")
		}
		if len(a.Description) > 4000 || !argutil.Plain(a.Description) || strings.Contains(a.Description, c.token) {
			return nil, bad("description is not valid text")
		}
		if tool == ToolCreateEvent {
			start, err := parseTime("start", a.Start, true)
			if err != nil {
				return nil, err
			}
			end, err := parseTime("end", a.End, true)
			if err != nil {
				return nil, err
			}
			if !start.Before(end) {
				return nil, bad("start must be before end")
			}
		} else if _, err := parseTime("due", a.Due, false); err != nil {
			return nil, err
		}
	}
	account := ""
	if len(a.Principals) > 0 || tool == ToolSetAssignees {
		account, err = c.account()
		if err != nil {
			return nil, err
		}
		if err := c.checkMembers(account, a.Principals); err != nil {
			return nil, err
		}
	}
	return &agendaSession{c: c, tool: tool, args: a, account: account}, nil
}

type agendaSession struct {
	c       *call
	tool    string
	args    agendaArgs
	etag    string
	account string
	current []string
	task    struct {
		Title  string `json:"title"`
		Status string `json:"status"`
		Etag   string `json:"etag"`
	}
}

func (s *agendaSession) Inspect() (uint64, error) {
	if s.tool == ToolSetAssignees {
		api, path := s.c.r.Tasks, tasksPath
		if s.args.ItemType == "event" {
			api, path = s.c.r.Calendar, eventsPath
		}
		if err := api.GetJSON(s.c.ctx, s.c.token, path+"/"+argutil.IDPath(s.args.ItemID), nil, &s.task); err != nil {
			return 0, err
		}
		if s.task.Etag == "" {
			return 0, bad("item has no revision and cannot be safely changed")
		}
		store, err := s.c.r.teams()
		if err != nil {
			return 0, err
		}
		current, err := store.Assignments(s.c.ctx, s.account, s.args.ItemType, s.args.ItemID)
		if err != nil {
			return 0, err
		}
		s.current = current
		b, err := json.Marshal(current)
		if err != nil {
			return 0, err
		}
		s.etag = string(b)
	}
	if s.tool == ToolCompleteTask {
		err := s.c.r.Tasks.GetJSON(s.c.ctx, s.c.token, tasksPath+"/"+argutil.IDPath(s.args.TaskID), nil, &s.task)
		if err != nil {
			return 0, err
		}
		if s.task.Etag == "" {
			return 0, bad("task has no revision and cannot be safely changed")
		}
		s.etag = s.task.Etag
	}
	data, err := json.Marshal(s.args)
	if err != nil {
		return 0, err
	}
	return argutil.Sum64(s.tool, string(data), s.account, s.task.Etag, s.task.Title, s.task.Status, s.etag), nil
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
	switch s.tool {
	case ToolCreateEvent:
		body := map[string]any{"summary": s.args.Title, "description": s.args.Description,
			"start": map[string]string{"dateTime": s.args.Start}, "end": map[string]string{"dateTime": s.args.End}}
		err := s.c.r.Calendar.SendJSON(s.c.ctx, http.MethodPost, s.c.token, eventsPath, nil, body, &out)
		if err != nil {
			if len(s.args.Principals) > 0 && errors.Is(err, googleapi.ErrUnreadable) {
				return nil, errors.New("event may exist but assignments were not saved")
			}
			return nil, err
		}
		if err := s.saveAssignments("event", out.ID); err != nil {
			return nil, err
		}
		return map[string]any{"eventId": out.ID}, nil
	case ToolCreateTask:
		body := map[string]any{"title": s.args.Title, "notes": s.args.Description}
		if s.args.Due != "" {
			body["due"] = s.args.Due
		}
		err := s.c.r.Tasks.SendJSON(s.c.ctx, http.MethodPost, s.c.token, tasksPath, nil, body, &out)
		if err != nil {
			if len(s.args.Principals) > 0 && errors.Is(err, googleapi.ErrUnreadable) {
				return nil, errors.New("task may exist but assignments were not saved")
			}
			return nil, err
		}
		if err := s.saveAssignments("task", out.ID); err != nil {
			return nil, err
		}
		return map[string]any{"taskId": out.ID}, nil
	case ToolSetAssignees:
		if err := s.saveAssignments(s.args.ItemType, s.args.ItemID); err != nil {
			return nil, err
		}
		return map[string]any{"itemType": s.args.ItemType, "itemId": s.args.ItemID, "principals": s.args.Principals}, nil
	case ToolCompleteTask:
		body := []byte(`{"status":"completed"}`)
		_, err := s.c.r.Tasks.Do(s.c.ctx, s.c.token, googleapi.Request{Method: http.MethodPatch,
			Path: tasksPath + "/" + argutil.IDPath(s.args.TaskID), Header: http.Header{"If-Match": {s.etag}},
			Body: body, ContentType: "application/json"}, googleapi.MaxBody)
		return map[string]any{"taskId": s.args.TaskID, "completed": true}, err
	}
	return nil, bad("unknown tool")
}

func (s *agendaSession) saveAssignments(kind, id string) error {
	if s.tool != ToolSetAssignees && len(s.args.Principals) == 0 {
		return nil
	}
	if id == "" {
		return errors.New("Google returned no item ID; check the account before retrying")
	}
	store, err := s.c.r.teams()
	if err == nil {
		if s.tool == ToolSetAssignees {
			err = store.SetAssignmentsIfCurrent(s.c.ctx, s.account, kind, id, s.args.Principals, s.current)
		} else {
			err = store.SetAssignments(s.c.ctx, s.account, kind, id, s.args.Principals)
		}
	}
	if err != nil {
		return fmt.Errorf("could not save assignments for %s %s: %w", kind, id, err)
	}
	return nil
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
	sample := map[string]any{"action": s.tool, "title": s.args.Title, "start": s.args.Start, "end": s.args.End, "due": s.args.Due, "taskId": s.args.TaskID}
	sample["principals"] = s.args.Principals
	sample["itemType"], sample["itemId"] = s.args.ItemType, s.args.ItemID
	if s.tool == ToolCompleteTask {
		sample["title"], _ = argutil.Runes(s.task.Title, 200)
		sample["status"] = s.task.Status
	}
	return contract.Preview{OperationID: env.Request.OperationID, Revision: contract.Revision{Schema: 1, Data: rev},
		ExpiresAt: r.Time().Add(24 * time.Hour), Summary: argutil.PlainJSON(map[string]any{"count": 1, "sample": sample})}, nil
}

func (r *Runtime) applyAgenda(ctx context.Context, env contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	return r.Runtime.Apply(env.Request.OperationID, rev, func() (writeflow.Session, error) {
		return r.prepareAgenda(ctx, env)
	})
}
