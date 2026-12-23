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
	"sync"
	"testing"

	"github.com/mudler/LocalAI/addons/forgejo/internal/fgapi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const token = "0123456789abcdef0123456789abcdef01234567"

// fake is a minimal Forgejo: it records the requests and answers fixed JSON.
type fake struct {
	mu   sync.Mutex
	log  []string
	body map[string]string // "METHOD path" -> request body
	srv  *httptest.Server
}

func newFake() *fake {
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
	DeferCleanup(f.srv.Close)
	return f
}

func (f *fake) env(op string, args map[string]any, key string) contract.Envelope {
	b, _ := json.Marshal(args)
	if key == "" {
		key = f.srv.URL
	}
	return contract.Envelope{Request: contract.Request{OperationID: op, Arguments: b, Credential: token, ResourceKey: key}}
}

func read(r *Runtime, env contract.Envelope) map[string]any {
	res, err := r.Read(context.Background(), env)
	Expect(err).ToNot(HaveOccurred())
	var out struct {
		Untrusted bool           `json:"untrusted"`
		Data      map[string]any `json:"data"`
	}
	Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
	Expect(out.Untrusted).To(BeTrue(), string(res.Payload))
	return out.Data
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestTools(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Forgejo add-on tools")
}

var _ = Describe("Forgejo tools", func() {
	It("runs the read tools", func() {
		f := newFake()
		r := New(fgapi.New()).WithDataDir(GinkgoT().TempDir())

		d := read(r, f.env("1", map[string]any{"tool": "check", "repo": "o/r"}, ""))
		Expect(d["login"]).To(Equal("bot"))
		d = read(r, f.env("1", map[string]any{"tool": "search-code", "repo": "o/r", "query": "needlehere"}, ""))
		Expect(d["total"]).To(Equal(float64(1)))
		Expect(string(mustJSON(d))).To(ContainSubstring("a.go"))
		Expect(d["scannedFiles"]).To(Equal(float64(2)))
		d = read(r, f.env("1", map[string]any{"tool": "search-issues", "repo": "o/r", "query": "crash"}, ""))
		items, _ := d["items"].([]any)
		Expect(items).To(HaveLen(1))
		d = read(r, f.env("1", map[string]any{"tool": "read-file", "repo": "o/r", "path": "a.go"}, ""))
		Expect(d["content"]).To(ContainSubstring("NeedleHere"))
		d = read(r, f.env("1", map[string]any{"tool": "list-tree", "repo": "o/r"}, ""))
		Expect(d["total"]).To(Equal(float64(3)))
		d = read(r, f.env("1", map[string]any{"tool": "get-pr-diff", "repo": "o/r", "number": 12, "file": "x.go"}, ""))
		Expect(d["additions"]).To(Equal(float64(1)))
		Expect(d["deletions"]).To(Equal(float64(1)))
	})

	It("refuses bad reads", func() {
		f := newFake()
		r := New(fgapi.New())
		cases := map[string]map[string]any{
			"another instance": {"tool": "search-issues", "repo": "o/r", "instance": "https://evil.example.org"},
			"bad repo":         {"tool": "read-file", "repo": "o/../r", "path": "a"},
			"bad path":         {"tool": "read-file", "repo": "o/r", "path": "../etc/passwd"},
			"unknown field":    {"tool": "search-issues", "repo": "o/r", "url": "http://x"},
			"unknown tool":     {"tool": "delete-repo", "repo": "o/r"},
		}
		for name, args := range cases {
			_, err := r.Read(context.Background(), f.env("1", args, ""))
			Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue(), "%s: err = %v", name, err)
		}
		// A key that is not a valid address is refused before any request.
		_, err := r.Read(context.Background(), f.env("1", map[string]any{"tool": "check"}, "http://example.org"))
		Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue(), "public http address accepted: %v", err)
	})

	It("creates a pull request once", func() {
		f := newFake()
		r := New(fgapi.New()).WithDataDir(GinkgoT().TempDir())
		env := f.env("op-1", map[string]any{"tool": "create-pr", "repo": "o/r", "title": "Add x", "head": "feat", "base": "main", "body": "why"}, "")
		pv, err := r.Preview(context.Background(), env)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(pv.Summary)).To(ContainSubstring("Open a pull request"))
		rc, err := r.Apply(context.Background(), env, pv.Revision)
		Expect(err).ToNot(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
		Expect(string(rc.Result.Payload)).To(ContainSubstring(`"number":12`))
		var sent map[string]any
		_ = json.Unmarshal([]byte(f.body["POST /api/v1/repos/o/r/pulls"]), &sent)
		Expect(sent["head"]).To(Equal("feat"))
		Expect(sent["base"]).To(Equal("main"))
		Expect(sent["body"]).To(ContainSubstring("localai-op:op-1"))
		// The same operation again returns the receipt and sends nothing.
		n := len(f.log)
		_, err = r.Apply(context.Background(), env, pv.Revision)
		Expect(err).ToNot(HaveOccurred())
		for _, l := range f.log[n:] {
			Expect(l).ToNot(HavePrefix("POST"), "repeated a change")
		}
	})

	It("refuses bad writes without sending anything", func() {
		f := newFake()
		r := New(fgapi.New()).WithDataDir(GinkgoT().TempDir())
		cases := map[string]map[string]any{
			"secret in body":  {"tool": "comment-issue", "repo": "o/r", "number": 1, "body": "my token " + token},
			"same branches":   {"tool": "create-pr", "repo": "o/r", "title": "t", "head": "main", "base": "main"},
			"bad head":        {"tool": "create-pr", "repo": "o/r", "title": "t", "head": "a..b", "base": "main"},
			"number on issue": {"tool": "create-issue", "repo": "o/r", "title": "t", "number": 3},
			"empty edit":      {"tool": "edit-issue", "repo": "o/r", "number": 1},
			"other instance":  {"tool": "create-issue", "repo": "o/r", "title": "t", "instance": "https://evil.example.org"},
		}
		for name, args := range cases {
			_, err := r.Preview(context.Background(), f.env("x", args, ""))
			Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue(), "%s: err = %v", name, err)
		}
		for _, l := range f.log {
			Expect(l).ToNot(HavePrefix("POST"))
			Expect(l).ToNot(HavePrefix("PATCH"))
		}
	})

	It("declares the tools its manifest lists", func() {
		raw, err := os.ReadFile("../../manifest.json")
		Expect(err).ToNot(HaveOccurred())
		var m struct {
			Capabilities struct {
				Tools           []string `json:"tools"`
				ToolDefinitions []struct {
					Name string `json:"name"`
					Kind string `json:"kind"`
				} `json:"toolDefinitions"`
			} `json:"capabilities"`
		}
		Expect(json.Unmarshal(raw, &m)).To(Succeed())
		want := map[string]bool{}
		for _, n := range Declared() {
			want[n] = true
		}
		Expect(m.Capabilities.Tools).To(HaveLen(len(want)))
		Expect(m.Capabilities.ToolDefinitions).To(HaveLen(len(want)))
		for _, d := range m.Capabilities.ToolDefinitions {
			Expect(want[d.Name]).To(BeTrue(), "tool %s differs between manifest and code", d.Name)
			Expect(d.Kind == "write").To(Equal(isWrite(d.Name)), "tool %s differs between manifest and code", d.Name)
		}
	})

	It("ships a manifest that validates", func() {
		raw, err := os.ReadFile("../../manifest.json")
		Expect(err).ToNot(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).ToNot(HaveOccurred())
		h := contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion,
			DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"}
		Expect(contract.ValidateManifest(m, h)).To(Succeed())
	})
})
