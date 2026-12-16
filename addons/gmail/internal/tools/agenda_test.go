// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/addons/gmail/internal/gmailapi"
	"github.com/mudler/LocalAI/addons/gmail/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestAgendaAccessAndReads(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing access token")
		}
		switch r.URL.Path {
		case "/calendar/v3/calendars/primary/events":
			if r.URL.Query().Get("singleEvents") != "true" || r.URL.Query().Get("timeMin") != "2026-01-01T00:00:00Z" {
				t.Error("calendar query was not preserved")
			}
			fmt.Fprint(w, `{"items":[{"id":"event1","summary":"Meeting"}],"nextPageToken":"next"}`)
		case "/tasks/v1/lists/@default/tasks":
			fmt.Fprint(w, `{"items":[{"id":"task1","title":"Work"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New())
	rt.Calendar.Base, rt.Tasks.Base = srv.URL, srv.URL
	ctx := context.Background()
	eventArgs := map[string]any{"label": "ALL", "timeMin": "2026-01-01T00:00:00Z"}
	event := envFor(token, "ALL", tools.ToolListEvents, eventArgs, tools.ScopeCalendarRead)
	result, err := rt.Read(ctx, event)
	if err != nil || !strings.Contains(string(result.Payload), `"event1"`) || !strings.Contains(string(result.Payload), `"untrusted":true`) {
		t.Fatalf("event list: %s %v", result.Payload, err)
	}
	task := envFor(token, "ALL", tools.ToolListTasks, map[string]any{"label": "ALL"}, tools.ScopeTasksWrite)
	if _, err := rt.Read(ctx, task); err != nil {
		t.Fatalf("write scope should permit task reads: %v", err)
	}
	for _, invalid := range []contract.Envelope{
		envFor(token, "Work", tools.ToolListEvents, map[string]any{"label": "Work"}, tools.ScopeCalendarRead),
		envFor(token, "ALL", tools.ToolListTasks, map[string]any{"label": "ALL"}),
		envFor(token, "ALL", tools.ToolListEvents, map[string]any{"label": "ALL", "timeMin": "bad"}, tools.ScopeCalendarRead),
	} {
		if _, err := rt.Read(ctx, invalid); err == nil {
			t.Error("expected refusal")
		}
	}
	if calls != 2 {
		t.Fatalf("refused requests reached Google: %d calls", calls)
	}
}

func TestAgendaWritesAndStaleTask(t *testing.T) {
	etag := `"v1"`
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/v1/lists/@default/tasks/task1":
			_ = json.NewEncoder(w).Encode(map[string]string{"etag": etag, "title": "Work", "status": "needsAction"})
		case r.Method == http.MethodPatch && r.URL.Path == "/tasks/v1/lists/@default/tasks/task1":
			if r.Header.Get("If-Match") != etag {
				t.Error("completion did not send the inspected revision")
			}

			writes++
			fmt.Fprint(w, `{}`)
		case r.Method == http.MethodPost && r.URL.Path == "/calendar/v3/calendars/primary/events":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["summary"] != "Meeting" {
				t.Errorf("bad event request: %v", err)
			}
			writes++
			fmt.Fprint(w, `{"id":"event1"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/tasks/v1/lists/@default/tasks":
			writes++
			fmt.Fprint(w, `{"id":"task2"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(t.TempDir())
	rt.Calendar.Base, rt.Tasks.Base = srv.URL, srv.URL
	ctx := context.Background()
	event := envFor(token, "ALL", tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Meeting", "start": "2026-01-01T10:00:00Z", "end": "2026-01-01T11:00:00Z"}, tools.ScopeCalendarWrite)
	event.Request.OperationID = "event"
	preview, err := rt.Preview(ctx, event)
	if err != nil {
		t.Fatal(err)
	}
	if rc, err := rt.Apply(ctx, event, preview.Revision); err != nil || rc.State != contract.ReceiptCommitted {
		t.Fatalf("event apply: %+v %v", rc, err)
	}
	if _, err := rt.Apply(ctx, event, preview.Revision); err != nil || writes != 1 {
		t.Fatal("event was sent twice")
	}
	task := envFor(token, "ALL", tools.ToolCreateTask, map[string]any{"label": "ALL", "title": "Work"}, tools.ScopeTasksWrite)
	task.Request.OperationID = "task"
	preview, err = rt.Preview(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if rc, err := rt.Apply(ctx, task, preview.Revision); err != nil || rc.State != contract.ReceiptCommitted {
		t.Fatalf("task apply: %+v %v", rc, err)
	}
	complete := envFor(token, "ALL", tools.ToolCompleteTask, map[string]any{"label": "ALL", "taskId": "task1"}, tools.ScopeTasksWrite)
	complete.Request.OperationID = "complete"
	preview, err = rt.Preview(ctx, complete)
	if err != nil {
		t.Fatal(err)
	}
	etag = `"v2"`
	if rc, err := rt.Apply(ctx, complete, preview.Revision); err != nil || rc.State != contract.ReceiptRejected || writes != 2 {
		t.Fatalf("stale task: %+v %v writes=%d", rc, err, writes)
	}
	complete.Request.OperationID = "complete-fresh"
	preview, err = rt.Preview(ctx, complete)
	if err != nil {
		t.Fatal(err)
	}
	if rc, err := rt.Apply(ctx, complete, preview.Revision); err != nil || rc.State != contract.ReceiptCommitted || writes != 3 {
		t.Fatalf("complete task: %+v %v", rc, err)
	}
}

func TestAgendaListsAndChanges(t *testing.T) {
	etag := `"v1"`
	writes := 0
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/v1/users/@me/lists":
			fmt.Fprint(w, `{"items":[{"id":"list1","title":"Team"}],"nextPageToken":"next"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/v1/lists/list1/tasks":
			if r.URL.Query().Get("showCompleted") != "true" || r.URL.Query().Get("showHidden") != "true" {
				t.Error("completed and hidden flags missing")
			}

			fmt.Fprint(w, `{"items":[{"id":"task1","title":"Work"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/v1/lists/list1/tasks/task1":
			_ = json.NewEncoder(w).Encode(map[string]string{"etag": etag, "title": "Work", "status": "completed"})
		case r.Method == http.MethodGet && r.URL.Path == "/calendar/v3/calendars/primary/events/event1":
			_ = json.NewEncoder(w).Encode(map[string]any{"etag": etag, "summary": "Meeting", "start": map[string]string{"dateTime": "2026-01-01T10:00:00Z"}, "end": map[string]string{"dateTime": "2026-01-01T11:00:00Z"}, "attendees": []map[string]string{{"email": "old@example.test"}}})
		case r.Method == http.MethodPatch || r.Method == http.MethodDelete:
			if r.Header.Get("If-Match") != etag {
				t.Errorf("missing inspected etag: %q", r.Header.Get("If-Match"))
			}
			if strings.Contains(r.URL.Path, "/calendar/") && r.URL.Query().Get("sendUpdates") != "all" {
				t.Error("calendar notification choice missing")
			}
			writes++
			lastBody = nil
			if r.Method == http.MethodPatch {
				if err := json.NewDecoder(r.Body).Decode(&lastBody); err != nil {
					t.Error(err)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(t.TempDir())
	rt.Calendar.Base, rt.Tasks.Base = srv.URL, srv.URL
	ctx := context.Background()
	for _, read := range []contract.Envelope{
		envFor(token, "ALL", tools.ToolListTaskLists, map[string]any{"label": "ALL"}, tools.ScopeTasksRead),
		envFor(token, "ALL", tools.ToolListTasks, map[string]any{"label": "ALL", "taskListId": "list1", "showHidden": true}, tools.ScopeTasksRead),
	} {
		if _, err := rt.Read(ctx, read); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		tool  string
		args  map[string]any
		scope string
		want  map[string]any
	}{
		{tools.ToolUpdateTask, map[string]any{"label": "ALL", "taskListId": "list1", "taskId": "task1", "due": "", "description": "Notes"}, tools.ScopeTasksWrite, map[string]any{"due": nil, "notes": "Notes"}},
		{tools.ToolReopenTask, map[string]any{"label": "ALL", "taskListId": "list1", "taskId": "task1"}, tools.ScopeTasksWrite, map[string]any{"status": "needsAction"}},
		{tools.ToolDeleteTask, map[string]any{"label": "ALL", "taskListId": "list1", "taskId": "task1"}, tools.ScopeTasksWrite, nil},
		{tools.ToolUpdateEvent, map[string]any{"label": "ALL", "eventId": "event1", "title": "Updated", "attendees": []string{"new@example.test"}, "sendUpdates": "all"}, tools.ScopeCalendarWrite, map[string]any{"summary": "Updated"}},
		{tools.ToolDeleteEvent, map[string]any{"label": "ALL", "eventId": "event1", "sendUpdates": "all"}, tools.ScopeCalendarWrite, nil},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			env := envFor(token, "ALL", tc.tool, tc.args, tc.scope)
			env.Request.OperationID = tc.tool
			preview, err := rt.Preview(ctx, env)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(tc.tool, "calendar") && !strings.Contains(string(preview.Summary), "old@example.test") {
				t.Error("preview omits current attendees")
			}
			before := writes
			etag = `"v2"`
			if receipt, err := rt.Apply(ctx, env, preview.Revision); err != nil || receipt.State != contract.ReceiptRejected || writes != before {
				t.Fatalf("stale revision: %+v %v", receipt, err)
			}
			env.Request.OperationID += "-fresh"
			preview, err = rt.Preview(ctx, env)
			if err != nil {
				t.Fatal(err)
			}
			if receipt, err := rt.Apply(ctx, env, preview.Revision); err != nil || receipt.State != contract.ReceiptCommitted || writes != before+1 {
				t.Fatalf("apply: %+v %v", receipt, err)
			}
			for key, value := range tc.want {
				if got, ok := lastBody[key]; !ok || got != value {
					t.Errorf("body %s = %v, want %v", key, got, value)
				}
			}
			etag = `"v1"`
		})
	}
}

func TestAgendaCreatesWithAttendeesAndSelectedList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		switch r.URL.Path {
		case "/calendar/v3/calendars/primary/events":
			if r.URL.Query().Get("sendUpdates") != "none" {
				t.Error("notifications should default to none")
			}
			people, ok := body["attendees"].([]any)
			if !ok || len(people) != 1 || people[0].(map[string]any)["email"] != "member@example.test" {
				t.Errorf("incorrect attendees: %#v", body["attendees"])
			}
			fmt.Fprint(w, `{"id":"event1"}`)
		case "/tasks/v1/lists/list1/tasks":
			if body["title"] != "Work" {
				t.Errorf("wrong task: %#v", body)
			}
			fmt.Fprint(w, `{"id":"task1"}`)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(t.TempDir())
	rt.Calendar.Base, rt.Tasks.Base = srv.URL, srv.URL
	ctx := context.Background()
	cases := []struct {
		tool  string
		args  map[string]any
		scope string
	}{
		{tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Meeting", "start": "2026-01-01T10:00:00Z", "end": "2026-01-01T11:00:00Z", "attendees": []string{"member@example.test"}}, tools.ScopeCalendarWrite},
		{tools.ToolCreateTask, map[string]any{"label": "ALL", "taskListId": "list1", "title": "Work"}, tools.ScopeTasksWrite},
	}
	for _, tc := range cases {
		env := envFor(token, "ALL", tc.tool, tc.args, tc.scope)
		env.Request.OperationID = tc.tool
		preview, err := rt.Preview(ctx, env)
		if err != nil {
			t.Fatal(err)
		}
		if receipt, err := rt.Apply(ctx, env, preview.Revision); err != nil || receipt.State != contract.ReceiptCommitted {
			t.Fatalf("%s: %+v %v", tc.tool, receipt, err)
		}
	}
	invalid := envFor(token, "ALL", tools.ToolUpdateEvent, map[string]any{"label": "ALL", "eventId": "event1", "attendees": []string{"x@example.test\nBcc: other@example.test"}}, tools.ScopeCalendarWrite)
	if _, err := rt.Preview(ctx, invalid); err == nil {
		t.Fatal("invalid attendee was accepted")
	}
}
