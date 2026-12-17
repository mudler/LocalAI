// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/mudler/LocalAI/addons/forgejo/internal/fgapi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

const token = "0123456789abcdef0123456789abcdef01234567"

// fake is a minimal Forgejo: it records the requests and answers fixed JSON.
type fake struct {
	mu   sync.Mutex
	log  []string
	body map[string]string // "METHOD path" -> request body
	srv  *httptest.Server
}

func newFake(t *testing.T) *fake {
	f := &fake{body: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token "+token {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.log = append(f.log, key)
		f.body[key] = string(b)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch key {
		case "GET /api/v1/user":
			_, _ = w.Write([]byte(`{"login":"bot"}`))
		case "GET /api/v1/repos/o/r":
			_, _ = w.Write([]byte(`{"full_name":"o/r","default_branch":"main"}`))
		case "GET /api/v1/repos/o/r/git/trees/main":
			_, _ = w.Write([]byte(`{"truncated":false,"tree":[{"path":"a.go","type":"blob","size":30},{"path":"img.png","type":"blob","size":9},{"path":"d","type":"tree"},{"path":"d/b.txt","type":"blob","size":12}]}`))
		case "GET /api/v1/repos/o/r/raw/a.go":
			_, _ = w.Write([]byte("package a\n\nfunc NeedleHere() {}\n"))
		case "GET /api/v1/repos/o/r/raw/d/b.txt":
			_, _ = w.Write([]byte("nothing\n"))
		case "GET /api/v1/repos/o/r/issues":
			w.Header().Set("X-Total-Count", "1")
			_, _ = w.Write([]byte(`[{"number":7,"title":"Crash on start","state":"open","user":{"login":"al"},"labels":[{"name":"bug"}],"comments":2,"html_url":"` + f.srv.URL + `/o/r/issues/7"}]`))
		case "GET /api/v1/repos/o/r/branches/feat", "GET /api/v1/repos/o/r/branches/main":
			_, _ = w.Write([]byte(`{"commit":{"id":"abc123"}}`))
		case "POST /api/v1/repos/o/r/pulls":
			_, _ = w.Write([]byte(`{"id":5,"number":12,"html_url":"` + f.srv.URL + `/o/r/pulls/12"}`))
		case "GET /api/v1/repos/o/r/pulls/12.diff":
			_, _ = w.Write([]byte("diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n"))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) env(t *testing.T, op string, args map[string]any, key string) contract.Envelope {
	b, _ := json.Marshal(args)
	if key == "" {
		key = f.srv.URL
	}
	return contract.Envelope{Request: contract.Request{OperationID: op, Arguments: b, Credential: token, ResourceKey: key}}
}

func read(t *testing.T, r *Runtime, env contract.Envelope) map[string]any {
	t.Helper()
	res, err := r.Read(context.Background(), env)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var out struct {
		Untrusted bool           `json:"untrusted"`
		Data      map[string]any `json:"data"`
	}
	if json.Unmarshal(res.Payload, &out) != nil || !out.Untrusted {
		t.Fatalf("result is not wrapped as untrusted: %s", res.Payload)
	}
	return out.Data
}

func TestReadTools(t *testing.T) {
	f := newFake(t)
	r := New(fgapi.New()).WithDataDir(t.TempDir())

	if d := read(t, r, f.env(t, "1", map[string]any{"tool": "check", "repo": "o/r"}, "")); d["login"] != "bot" {
		t.Errorf("check: %v", d)
	}
	d := read(t, r, f.env(t, "1", map[string]any{"tool": "search-code", "repo": "o/r", "query": "needlehere"}, ""))
	if d["total"] != float64(1) || !strings.Contains(string(mustJSON(d)), "a.go") || d["scannedFiles"] != float64(2) {
		t.Errorf("search-code: %v", d)
	}
	d = read(t, r, f.env(t, "1", map[string]any{"tool": "search-issues", "repo": "o/r", "query": "crash"}, ""))
	if items, _ := d["items"].([]any); len(items) != 1 {
		t.Errorf("search-issues: %v", d)
	}
	d = read(t, r, f.env(t, "1", map[string]any{"tool": "read-file", "repo": "o/r", "path": "a.go"}, ""))
	if !strings.Contains(d["content"].(string), "NeedleHere") {
		t.Errorf("read-file: %v", d)
	}
	d = read(t, r, f.env(t, "1", map[string]any{"tool": "list-tree", "repo": "o/r"}, ""))
	if d["total"] != float64(3) {
		t.Errorf("list-tree: %v", d)
	}
	d = read(t, r, f.env(t, "1", map[string]any{"tool": "get-pr-diff", "repo": "o/r", "number": 12, "file": "x.go"}, ""))
	if d["additions"] != float64(1) || d["deletions"] != float64(1) {
		t.Errorf("get-pr-diff: %v", d)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestReadRefusals(t *testing.T) {
	f := newFake(t)
	r := New(fgapi.New())
	cases := map[string]map[string]any{
		"another instance": {"tool": "search-issues", "repo": "o/r", "instance": "https://evil.example.org"},
		"bad repo":         {"tool": "read-file", "repo": "o/../r", "path": "a"},
		"bad path":         {"tool": "read-file", "repo": "o/r", "path": "../etc/passwd"},
		"unknown field":    {"tool": "search-issues", "repo": "o/r", "url": "http://x"},
		"unknown tool":     {"tool": "delete-repo", "repo": "o/r"},
	}
	for name, args := range cases {
		if _, err := r.Read(context.Background(), f.env(t, "1", args, "")); !errors.Is(err, protocol.ErrBadRequest) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// A key that is not a valid address is refused before any request.
	if _, err := r.Read(context.Background(), f.env(t, "1", map[string]any{"tool": "check"}, "http://example.org")); !errors.Is(err, protocol.ErrBadRequest) {
		t.Errorf("public http address accepted: %v", err)
	}
}

func TestCreatePR(t *testing.T) {
	f := newFake(t)
	r := New(fgapi.New()).WithDataDir(t.TempDir())
	env := f.env(t, "op-1", map[string]any{"tool": "create-pr", "repo": "o/r", "title": "Add x", "head": "feat", "base": "main", "body": "why"}, "")
	pv, err := r.Preview(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pv.Summary), "Open a pull request") {
		t.Errorf("summary: %s", pv.Summary)
	}
	rc, err := r.Apply(context.Background(), env, pv.Revision)
	if err != nil || rc.State != contract.ReceiptCommitted {
		t.Fatalf("apply: %v %+v", err, rc)
	}
	if !strings.Contains(string(rc.Result.Payload), `"number":12`) {
		t.Errorf("receipt: %s", rc.Result.Payload)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(f.body["POST /api/v1/repos/o/r/pulls"]), &sent)
	if sent["head"] != "feat" || sent["base"] != "main" || !strings.Contains(sent["body"].(string), "localai-op:op-1") {
		t.Errorf("request: %v", sent)
	}
	// The same operation again returns the receipt and sends nothing.
	n := len(f.log)
	if _, err := r.Apply(context.Background(), env, pv.Revision); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.log[n:] {
		if strings.HasPrefix(l, "POST") {
			t.Errorf("repeated a change: %s", l)
		}
	}
}

func TestWriteRefusals(t *testing.T) {
	f := newFake(t)
	r := New(fgapi.New()).WithDataDir(t.TempDir())
	cases := map[string]map[string]any{
		"secret in body":  {"tool": "comment-issue", "repo": "o/r", "number": 1, "body": "my token " + token},
		"same branches":   {"tool": "create-pr", "repo": "o/r", "title": "t", "head": "main", "base": "main"},
		"bad head":        {"tool": "create-pr", "repo": "o/r", "title": "t", "head": "a..b", "base": "main"},
		"number on issue": {"tool": "create-issue", "repo": "o/r", "title": "t", "number": 3},
		"empty edit":      {"tool": "edit-issue", "repo": "o/r", "number": 1},
		"other instance":  {"tool": "create-issue", "repo": "o/r", "title": "t", "instance": "https://evil.example.org"},
	}
	for name, args := range cases {
		if _, err := r.Preview(context.Background(), f.env(t, "x", args, "")); !errors.Is(err, protocol.ErrBadRequest) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for _, l := range f.log {
		if strings.HasPrefix(l, "POST") || strings.HasPrefix(l, "PATCH") {
			t.Errorf("a refused write sent %s", l)
		}
	}
}

func TestDeclaredMatchesManifest(t *testing.T) {
	raw, err := os.ReadFile("../../manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Capabilities struct {
			Tools           []string `json:"tools"`
			ToolDefinitions []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
			} `json:"toolDefinitions"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, n := range Declared() {
		want[n] = true
	}
	if len(m.Capabilities.Tools) != len(want) || len(m.Capabilities.ToolDefinitions) != len(want) {
		t.Fatalf("manifest lists %d tools and %d definitions, code %d", len(m.Capabilities.Tools), len(m.Capabilities.ToolDefinitions), len(want))
	}
	for _, d := range m.Capabilities.ToolDefinitions {
		if !want[d.Name] || (d.Kind == "write") != isWrite(d.Name) {
			t.Errorf("tool %s differs between manifest and code", d.Name)
		}
	}
}

func TestManifestValidates(t *testing.T) {
	raw, err := os.ReadFile("../../manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := contract.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	h := contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion,
		DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"}
	if err := contract.ValidateManifest(m, h); err != nil {
		t.Fatal(err)
	}
}
