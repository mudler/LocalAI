// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/addons/gmail/internal/gmailapi"
	"github.com/mudler/LocalAI/addons/gmail/internal/tools"
)

func TestTeamMapping(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "team-members.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"accounts":{"team@example.com":[{"id":1,"telegramId":"12345","email":"a@example.com","name":"Alice","aliases":["Al"]},{"id":2,"telegramId":"23456","email":"","name":"Bob","aliases":[]}],"other@example.com":[{"id":1,"name":"Other"}]}}`)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/gmail/v1/users/me/profile" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") == "Bearer other-token" {
			fmt.Fprint(w, `{"emailAddress":"other@example.com"}`)
		} else {
			fmt.Fprint(w, `{"emailAddress":"Team@example.com"}`)
		}
	}))
	defer srv.Close()
	rt := tools.New(gmailapi.New()).WithDataDir(dir)
	rt.API.Base = srv.URL
	read := func(tok, key, label string) (string, error) {
		result, err := rt.Read(context.Background(), envFor(tok, key, tools.ToolListTeam, map[string]any{"label": label}))
		return string(result.Payload), err
	}
	result, err := read(token, "ALL", "ALL")
	if err != nil || !strings.Contains(result, `"telegramId":"12345"`) || !strings.Contains(result, `"aliases":["Al"]`) || strings.Contains(result, `"Other"`) {
		t.Fatalf("mapping: %s %v", result, err)
	}
	result, err = read("other-token", "ALL", "ALL")
	if err != nil || !strings.Contains(result, `"Other"`) || strings.Contains(result, `"Alice"`) {
		t.Fatalf("account isolation: %s %v", result, err)
	}
	before := calls
	if _, err := read(token, "Work", "Work"); err == nil || calls != before {
		t.Fatalf("label restriction: %v", err)
	}
	for _, invalid := range []string{
		`{"accounts":{"team@example.com":[{"id":1,"name":"Alice","aliases":["Bob"]},{"id":2,"name":"bob"}]}}`,
		`{"accounts":{"team@example.com":[{"id":1,"name":"Alice"},{"id":1,"name":"Bob"}]}}`,
		`{"accounts":{"team@example.com":[{"id":1,"name":"Alice","telegramId":"@alice"}]}}`,
		`{"accounts":{"team@example.com":[{"id":1,"name":"Alice","typo":1}]}}`,
		`{"accounts":{}}`,
		`{"accounts":{"team@example.com":[]}} {}`,
	} {
		write(invalid)
		if result, err := read(token, "ALL", "ALL"); err == nil {
			t.Errorf("accepted invalid mapping %s: %s", invalid, result)
		}
	}
	write(`{"accounts":{"team@example.com":[{"id":3,"name":"Carol","telegramId":"345"}]}}`)
	result, err = read(token, "ALL", "ALL")
	if err != nil || !strings.Contains(result, `"Carol"`) {
		t.Fatalf("mapping update not read: %s %v", result, err)
	}
}
