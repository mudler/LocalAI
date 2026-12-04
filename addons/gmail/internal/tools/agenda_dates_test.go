// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/addons/gmail/internal/gmailapi"
	"github.com/mudler/LocalAI/addons/gmail/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestCalendarAllDayAndLocation(t *testing.T) {
	var body map[string]any
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"etag":"v1","summary":"Old","location":"Old place","start":{"dateTime":"2026-03-01T10:00:00Z"},"end":{"dateTime":"2026-03-01T11:00:00Z"}}`)
			return
		}
		body = nil
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		writes++
		fmt.Fprint(w, `{"id":"event1"}`)
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(t.TempDir())
	rt.Calendar.Base = srv.URL
	ctx := context.Background()
	cases := []struct {
		name, tool string
		args       map[string]any
		start, end map[string]string
		location   string
	}{
		{"one-day", tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Day", "start": "2026-03-01", "end": "2026-03-02", "location": "Office"}, map[string]string{"date": "2026-03-01"}, map[string]string{"date": "2026-03-02"}, "Office"},
		{"multi-day", tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Trip", "start": "2026-12-30", "end": "2027-01-03", "location": "Rome"}, map[string]string{"date": "2026-12-30"}, map[string]string{"date": "2027-01-03"}, "Rome"},
		{"leap-day", tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Leap", "start": "2028-02-29", "end": "2028-03-01", "location": "Rome"}, map[string]string{"date": "2028-02-29"}, map[string]string{"date": "2028-03-01"}, "Rome"},
		{"timed-multi-day", tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Trip", "start": "2026-03-01T10:00:00+01:00", "end": "2026-03-03T11:00:00+01:00", "location": "Rome"}, map[string]string{"dateTime": "2026-03-01T10:00:00+01:00"}, map[string]string{"dateTime": "2026-03-03T11:00:00+01:00"}, "Rome"},
		{"update-conversion", tools.ToolUpdateEvent, map[string]any{"label": "ALL", "eventId": "event1", "start": "2026-03-01", "end": "2026-03-03", "location": ""}, map[string]string{"date": "2026-03-01"}, map[string]string{"date": "2026-03-03"}, ""},
		{"update-to-timed", tools.ToolUpdateEvent, map[string]any{"label": "ALL", "eventId": "event1", "start": "2026-03-01T10:00:00Z", "end": "2026-03-02T11:00:00Z", "location": "Office"}, map[string]string{"dateTime": "2026-03-01T10:00:00Z"}, map[string]string{"dateTime": "2026-03-02T11:00:00Z"}, "Office"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := envFor(token, "ALL", tc.tool, tc.args, tools.ScopeCalendarWrite)
			env.Request.OperationID = tc.name
			preview, err := rt.Preview(ctx, env)
			if err != nil {
				t.Fatal(err)
			}
			if tc.tool == tools.ToolUpdateEvent && !strings.Contains(string(preview.Summary), "Old place") {
				t.Fatal("current location missing from preview")
			}
			receipt, err := rt.Apply(ctx, env, preview.Revision)
			if err != nil || receipt.State != contract.ReceiptCommitted {
				t.Fatalf("apply: %+v %v", receipt, err)
			}
			for key, want := range map[string]map[string]string{"start": tc.start, "end": tc.end} {
				expected := make(map[string]any)
				for k, v := range want {
					expected[k] = v
				}
				if tc.tool == tools.ToolUpdateEvent {
					other := "date"
					if _, ok := want["date"]; ok {
						other = "dateTime"
					}
					expected[other] = nil
				}
				if !reflect.DeepEqual(body[key], expected) {
					t.Errorf("%s = %v; want %v", key, body[key], expected)
				}
			}
			if body["location"] != tc.location {
				t.Errorf("location = %v", body["location"])
			}
		})
	}
	before := writes
	for i, dates := range [][2]string{
		{"2026-03-01", "2026-03-01"}, {"2026-02-30", "2026-03-03"},
		{"2026-03-01", "2026-03-03T10:00:00Z"}, {"2026-03-03", "2026-03-01"},
	} {
		env := envFor(token, "ALL", tools.ToolCreateEvent, map[string]any{"label": "ALL", "title": "Bad", "start": dates[0], "end": dates[1]}, tools.ScopeCalendarWrite)
		env.Request.OperationID = fmt.Sprintf("invalid-%d", i)
		if _, err := rt.Preview(ctx, env); err == nil {
			t.Errorf("accepted invalid range %v", dates)
		}
	}
	if writes != before {
		t.Fatal("invalid range reached Google")
	}
	env := envFor(token, "ALL", tools.ToolUpdateEvent, map[string]any{"label": "ALL", "eventId": "event1", "title": "New"}, tools.ScopeCalendarWrite)
	env.Request.OperationID = "preserve-location"
	preview, err := rt.Preview(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Apply(ctx, env, preview.Revision); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["location"]; ok {
		t.Fatal("omitted location must not be changed")
	}
}

func TestCreateTaskList(t *testing.T) {
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/tasks/v1/users/@me/lists" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["title"] != "Books" {
			t.Errorf("unexpected body %v: %v", body, err)
		}
		writes++
		fmt.Fprint(w, `{"id":"list1"}`)
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(t.TempDir())
	rt.Tasks.Base = srv.URL
	ctx := context.Background()
	env := envFor(token, "ALL", tools.ToolCreateTaskList, map[string]any{"label": "ALL", "title": "Books"}, tools.ScopeTasksWrite)
	env.Request.OperationID = "create-list"
	preview, err := rt.Preview(ctx, env)
	if err != nil || !strings.Contains(string(preview.Summary), "Books") {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	changed := envFor(token, "ALL", tools.ToolCreateTaskList, map[string]any{"label": "ALL", "title": "Changed"}, tools.ScopeTasksWrite)
	changed.Request.OperationID = "stale-list"
	if rejected, err := rt.Apply(ctx, changed, preview.Revision); err != nil || rejected.State != contract.ReceiptRejected || writes != 0 {
		t.Fatal("changed list title was accepted after preview")
	}
	receipt, err := rt.Apply(ctx, env, preview.Revision)
	if err != nil || receipt.State != contract.ReceiptCommitted || !strings.Contains(string(receipt.Result.Payload), `"taskListId":"list1"`) {
		t.Fatalf("apply: %+v %v", receipt, err)
	}

	if _, err := rt.Apply(ctx, env, preview.Revision); err != nil || writes != 1 {
		t.Fatal("task list was created more than once")
	}

	withoutScope := envFor(token, "ALL", tools.ToolCreateTaskList, map[string]any{"label": "ALL", "title": "Books"}, tools.ScopeTasksRead)
	if _, err := rt.Preview(ctx, withoutScope); err == nil {
		t.Fatal("creation accepted without write scope")
	}
	withoutAll := envFor(token, "Work", tools.ToolCreateTaskList, map[string]any{"label": "Work", "title": "Books"}, tools.ScopeTasksWrite)
	if _, err := rt.Preview(ctx, withoutAll); err == nil {
		t.Fatal("creation accepted without ALL")
	}
}

func TestCreateTaskListUncertainResponseIsNotRepeated(t *testing.T) {
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes++
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(t.TempDir())
	rt.Tasks.Base = srv.URL
	ctx := context.Background()
	env := envFor(token, "ALL", tools.ToolCreateTaskList, map[string]any{"label": "ALL", "title": "Books"}, tools.ScopeTasksWrite)
	env.Request.OperationID = "uncertain-list"
	preview, err := rt.Preview(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Apply(ctx, env, preview.Revision); err == nil {
		t.Fatal("response without a list ID was accepted")
	}
	if _, err := rt.Apply(ctx, env, preview.Revision); err == nil || writes != 1 {
		t.Fatal("uncertain creation was repeated")
	}
}
