// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/addons/gmail/internal/gmailapi"
	"github.com/mudler/LocalAI/addons/gmail/internal/team"
	"github.com/mudler/LocalAI/addons/gmail/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestTeamAssignmentsThroughAgenda(t *testing.T) {
	dir := t.TempDir()
	store, err := team.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, id := range []string{"alice-id", "bob-id"} {
		if err := store.AddMember(ctx, "team@example.com", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/gmail/v1/users/me/profile":
			if r.Header.Get("Authorization") == "Bearer other-token" {
				fmt.Fprint(w, `{"emailAddress":"other@example.com"}`)
			} else {
				fmt.Fprint(w, `{"emailAddress":"TEAM@example.com"}`)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/tasks/v1/lists/@default/tasks":
			posts++
			fmt.Fprint(w, `{"id":"task1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/v1/lists/@default/tasks":
			fmt.Fprint(w, `{"items":[{"id":"task1"},{"id":"task2"}],"nextPageToken":"next"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/v1/lists/@default/tasks/task1":
			fmt.Fprint(w, `{"id":"task1","title":"Work","etag":"v1"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/calendar/v3/calendars/primary/events":
			fmt.Fprint(w, `{"id":"event1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/calendar/v3/calendars/primary/events":
			fmt.Fprint(w, `{"items":[{"id":"event1"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", 500)
		}
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(dir)
	rt.API.Base, rt.Tasks.Base, rt.Calendar.Base = srv.URL, srv.URL, srv.URL
	create := envFor(token, "ALL", tools.ToolCreateTask, map[string]any{
		"label": "ALL", "title": "Work", "principals": []string{"alice-id", "bob-id"},
	}, tools.ScopeTasksWrite)
	create.Request.OperationID = "team-create"
	preview, err := rt.Preview(ctx, create)
	if err != nil || !strings.Contains(string(preview.Summary), "alice-id") {
		t.Fatalf("preview: %s %v", preview.Summary, err)
	}
	receipt, err := rt.Apply(ctx, create, preview.Revision)
	if err != nil || receipt.State != contract.ReceiptCommitted {
		t.Fatalf("create: %+v %v", receipt, err)
	}
	if _, err := rt.Apply(ctx, create, preview.Revision); err != nil || posts != 1 {
		t.Fatalf("duplicate create: %d %v", posts, err)
	}
	list := envFor(token, "ALL", tools.ToolListTasks, map[string]any{"label": "ALL", "principal": "alice-id"}, tools.ScopeTasksRead)
	result, err := rt.Read(ctx, list)
	if err != nil || !strings.Contains(string(result.Payload), "alice-id") || strings.Contains(string(result.Payload), `"task2"`) || !strings.Contains(string(result.Payload), `"next"`) {
		t.Fatalf("filtered list: %s %v", result.Payload, err)
	}
	set := envFor(token, "ALL", tools.ToolSetAssignees, map[string]any{"label": "ALL", "itemType": "task", "itemId": "task1", "principals": []string{"bob-id"}}, tools.ScopeTasksWrite)
	set.Request.OperationID = "team-set"
	preview, err = rt.Preview(ctx, set)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err = rt.Apply(ctx, set, preview.Revision)
	if err != nil || receipt.State != contract.ReceiptCommitted {
		t.Fatalf("set: %+v %v", receipt, err)
	}
	result, err = rt.Read(ctx, list)
	if err != nil || strings.Contains(string(result.Payload), `"task1"`) {
		t.Fatalf("old assignee still sees task: %s %v", result.Payload, err)
	}
	bad := envFor(token, "ALL", tools.ToolCreateTask, map[string]any{"label": "ALL", "title": "No", "principals": []string{"unknown"}}, tools.ScopeTasksWrite)
	bad.Request.OperationID = "bad-member"
	if _, err := rt.Preview(ctx, bad); err == nil || posts != 1 {
		t.Fatalf("unknown member not rejected: %v", err)
	}
	event := envFor(token, "ALL", tools.ToolCreateEvent, map[string]any{
		"label": "ALL", "title": "Meeting", "start": "2026-01-01T10:00:00Z", "end": "2026-01-01T11:00:00Z", "principals": []string{"alice-id"},
	}, tools.ScopeCalendarWrite)
	event.Request.OperationID = "team-event"
	preview, err = rt.Preview(ctx, event)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err = rt.Apply(ctx, event, preview.Revision)
	if err != nil || receipt.State != contract.ReceiptCommitted {
		t.Fatalf("event: %+v %v", receipt, err)
	}
	eventList := envFor(token, "ALL", tools.ToolListEvents, map[string]any{"label": "ALL", "principal": "alice-id"}, tools.ScopeCalendarRead)
	result, err = rt.Read(ctx, eventList)
	if err != nil || !strings.Contains(string(result.Payload), `"event1"`) || !strings.Contains(string(result.Payload), `"alice-id"`) {
		t.Fatalf("event assignments: %s %v", result.Payload, err)
	}
	other := envFor("other-token", "ALL", tools.ToolListTeam, map[string]any{"label": "ALL"})
	result, err = rt.Read(ctx, other)
	if err != nil || strings.Contains(string(result.Payload), "alice-id") {
		t.Fatalf("other account sees roster: %s %v", result.Payload, err)
	}
}
