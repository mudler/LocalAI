// SPDX-License-Identifier: MIT
package ssh_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	chatstore "github.com/mudler/LocalAI/core/services/studio/store"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/addons/ssh/internal/sshclient"
	"github.com/mudler/LocalAI/addons/ssh/internal/tools"
	"github.com/mudler/LocalAI/addons/ssh/sshtest"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Run the actual authenticated runtime handler in another process. The
// frontend has no path to the runtime's staging area.
func TestOutputRuntimeHelper(t *testing.T) {
	if os.Getenv("SSH_CAPTURE_TEST_CHILD") != "yes" {
		return
	}
	s := httptest.NewServer(protocol.Handler(protocol.Startup{Credential: "fixture-token", Registration: protocol.Registration{AddonID: "ssh", Generation: 1, Incarnation: "fixture"}, Limits: contract.DefaultLimits()}, tools.New()))
	defer s.Close()
	fmt.Println(s.URL)
	io.Copy(io.Discard, os.Stdin)
}
func TestCapturedOutputReadFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOutputRuntimeHelper$")
	cmd.Env = append(os.Environ(), "SSH_CAPTURE_TEST_CHILD=yes")
	stdin, e := cmd.StdinPipe()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(e)
	stdout, e := cmd.StdoutPipe()
	check(e)
	check(cmd.Start())
	defer func() { stdin.Close(); check(cmd.Wait()) }()
	url, e := bufio.NewReader(stdout).ReadString('\n')
	check(e)
	post := func(path string, data any) *http.Response {
		b, e := json.Marshal(data)
		check(e)
		q, e := http.NewRequestWithContext(ctx, "POST", strings.TrimSpace(url)+path, bytes.NewReader(b))
		check(e)
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Authorization", "Bearer fixture-token")
		q.Header.Set("X-LocalAI-Incarnation", "fixture")
		resp, e := http.DefaultClient.Do(q)
		check(e)
		if resp.StatusCode != 200 {
			resp.Body.Close()
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		return resp
	}
	decode := func(path string, data, dst any) {
		r := post(path, data)
		defer r.Body.Close()
		check(json.NewDecoder(r.Body).Decode(dst))
	}
	want := "FIRST" + strings.Repeat("w", (3<<20)-9) + "LAST"
	srv := sshtest.New(sshtest.Options{User: "fixture", Password: "fixture-pass", Handler: func(_ string, s sshtest.Streams) int {
		io.WriteString(s.Stdout, want)
		io.WriteString(s.Stderr, "fixture-pass")
		return 7
	}})
	defer srv.Close()
	host := "fixture@" + srv.Address() + "#sha256=" + sshclient.PinHex(srv.HostKey())
	args, e := json.Marshal(map[string]string{"tool": "run", "command": "fixture", "host": host})
	check(e)
	env := contract.Envelope{Authority: contract.Authority{Actor: contract.Actor{UserID: "alice", Mode: "named-user", CredentialID: "session"}, Scope: "preview", ExpiresAt: time.Now().Add(time.Minute)}, Request: contract.Request{AddonID: "ssh", Generation: 1, ResourceID: "target", OperationID: "run-once", Action: "write", Arguments: args, ResourceKey: host, Credential: "fixture:fixture-pass"}}
	var p contract.Preview
	decode("/preview", env, &p)
	env.Authority.Scope = "apply"
	var rc contract.Receipt
	decode("/apply", protocol.ApplyRequest{Envelope: env, Revision: p.Revision}, &rc)
	if len(rc.Result.Outputs) != 2 || !bytes.Contains(rc.Result.Payload, []byte(`"exitCode":7`)) {
		t.Fatal("missing exit or output descriptions")
	}
	bs, e := blob.NewFS(t.TempDir())
	check(e)
	ws, e := jsonstore.New("", bs, jsonstore.Options{Admin: files.AdminPrincipal})
	check(e)
	fs := files.New(ws)
	check(fs.EnsureHome(ctx, "alice"))
	actor := workspace.Actor{Principal: "alice", ChatID: "invoking"}
	chats, e := chatstore.NewJSON("")
	check(e)
	check(chats.CreateChat(ctx, session.ChatRecord{Principal: actor.Principal, ID: actor.ChatID}))
	fs.SetOutputStore(chats)
	view, e := session.BuildView(ctx, ws, actor, session.HomePath("alice"), "", nil, slog.New(slog.DiscardHandler))
	check(e)
	access, e := session.NewAccess(actor, view)
	check(e)
	var read session.Tool
	for _, tool := range fs.Tools(access) {
		if tool.Name == "read_file" {
			read = tool
		}
	}
	env.Authority.Scope = "output"
	env.Request.Credential = ""
	env.Request.ResourceKey = ""
	paths := map[string]string{}
	for _, o := range rc.Result.Outputs {
		resp := post("/output", protocol.OutputRequest{Envelope: env, Handle: o.Handle})
		path, e := fs.SaveOutput(ctx, actor, o.Name, o.Size, resp.Body)
		resp.Body.Close()
		check(e)
		paths[o.Name] = path
		foreign := actor
		foreign.ChatID = "another"
		if _, _, err := fs.OpenOutput(ctx, foreign, path); err == nil {
			t.Fatal("other chat could open output")
		}
	}
	page := func(name string, off int) string {
		b, e := json.Marshal(map[string]any{"path": paths[name], "byteOffset": off})
		check(e)
		s, e := read.Run(ctx, b)
		check(e)
		return s
	}
	if page("stderr.txt", 0) != "[redacted]" {
		t.Fatal("stderr not scrubbed")
	}
	var got strings.Builder
	for got.Len() < len(want) {
		part, more, ok := strings.Cut(page("stdout.txt", got.Len()), "\n[continue with byteOffset ")
		got.WriteString(part)
		if !ok {
			break
		}
		if more != strconv.Itoa(got.Len())+"]" {
			t.Fatal("bad continuation")
		}
	}
	if got.String() != want || len(srv.Commands()) != 1 {
		t.Fatal("incorrect output or execution count")
	}
	check(chats.DeleteChat(ctx, actor.Principal, actor.ChatID))
	if _, _, err := fs.OpenOutput(ctx, actor, paths["stdout.txt"]); err == nil {
		t.Fatal("deleted output readable")
	}
}
