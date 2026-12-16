// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/backends"
	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/addons/sandbox/internal/tools"
	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/runner"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fakeRunner struct {
	got []runner.Request
	out string
	err error
}

func (f *fakeRunner) Run(_ context.Context, r runner.Request) (string, error) {
	f.got = append(f.got, r)
	return f.out, f.err
}

func env(tool, user, conv string, args map[string]any) contract.Envelope {
	args["tool"] = tool
	raw, _ := json.Marshal(args)
	return contract.Envelope{
		Request:   contract.Request{AddonID: "sandbox", ResourceID: conv, OperationID: "t0123456789abcdef", Generation: 1, Action: "act", Arguments: raw},
		Authority: contract.Authority{Actor: contract.Actor{UserID: user, CredentialID: "chats", Mode: "named-user"}, Scope: "act", ExpiresAt: time.Now().Add(time.Minute)},
	}
}

type fakeProfileSettings struct {
	fakeSettings
	states  []profiles.State
	chats   map[string][2]string
	current map[string]string
}

func (f *fakeProfileSettings) ProfileStates(context.Context) []profiles.State { return f.states }
func (f *fakeProfileSettings) ChatSandbox(user, conv string) (string, string, bool) {
	c, ok := f.chats[user+"/"+conv]
	return c[0], c[1], ok
}
func (f *fakeProfileSettings) CurrentImage(p string) string { return f.current[p] }

func TestTools(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Sandbox Tools Suite")
}

func act(r tools.Runner, e contract.Envelope) (map[string]any, error) {
	res, err := tools.New(r, nil, nil).(contract.ActRuntime).Act(context.Background(), e)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
	return out, nil
}

// fakeSettings records what the admin tools did.
type fakeSettings struct {
	st      backends.Status
	set     []backends.Setting
	phrases []string
	limits  []time.Duration
	shared  []bool
	reset   int
	err     error
}

func (f *fakeSettings) Status() backends.Status { return f.st }
func (f *fakeSettings) Set(b backends.Setting) error {
	f.set = append(f.set, b)
	return f.err
}
func (f *fakeSettings) ConfirmHost(p string) error { f.phrases = append(f.phrases, p); return f.err }
func (f *fakeSettings) Reset()                     { f.reset++ }
func (f *fakeSettings) SetStartLimit(d time.Duration) error {
	f.limits = append(f.limits, d)
	return f.err
}

func (f *fakeSettings) SetSharedBase(on bool) error {
	f.shared = append(f.shared, on)
	return f.err
}

type fakeAdmin map[string]bool

func (a fakeAdmin) IsAdmin(_ context.Context, opID string) bool { return a[opID] }

func read(rt contract.Runtime, tool, user string, args map[string]any, op string) map[string]any {
	e := env(tool, user, "", args)
	e.Request.Action = "read"
	e.Authority.Scope = "read"
	e.Request.OperationID = op
	res, err := rt.Read(context.Background(), e)
	Expect(err).NotTo(HaveOccurred(), tool)
	var out map[string]any
	_ = json.Unmarshal(res.Payload, &out)
	return out
}

type closingRunner struct {
	fakeRunner
	closed int
	err    error
}

func (c *closingRunner) Close(context.Context) error { c.closed++; return c.err }

// hookRunner runs fn in place of a call.
type hookRunner struct {
	fn func(ctx context.Context) (string, error)
}

func (h hookRunner) Run(ctx context.Context, _ runner.Request) (string, error) { return h.fn(ctx) }

var _ = Describe("Sandbox tools", func() {
	It("shows what the call does before its command on the progress read, and gives the model the words of a failure", func() {
		var rt contract.Runtime
		var seen map[string]any
		rt = tools.New(hookRunner{fn: func(ctx context.Context) (string, error) {
			runner.ReportProgress(ctx, "Syncing your files into the sandbox (12s)")
			seen = read(rt, contract.ToolProgressTool, "alice", map[string]any{"invocation": "t0123456789abcdef"}, "p0123456789abcdef")
			return "", &runner.PrepareError{Stage: "syncing your files into the sandbox", Elapsed: 9 * time.Minute, Limit: 8 * time.Minute}
		}}, nil, nil)
		res, err := rt.(contract.ActRuntime).Act(context.Background(), env("bash", "alice", "conv1", map[string]any{"command": "ls"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(seen).To(HaveKeyWithValue("progress", HaveKeyWithValue("message", "Syncing your files into the sandbox (12s)")))
		var out map[string]any
		Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
		Expect(out["ok"]).To(Equal(false))
		Expect(out["error"]).To(And(ContainSubstring("not ready in time"), ContainSubstring("without the sandbox")))
	})

	It("lets only an administrator set the start limit, and does not stop the sandboxes for it", func() {
		f := &fakeSettings{st: backends.Status{StartLimit: backends.StartLimitStatus{Minutes: 10, Min: 1, Max: 25, Default: 10}}}
		rt := tools.New(&fakeRunner{}, f, fakeAdmin{"r0123456789abcdef": true})
		got := read(rt, tools.ToolSetStartLimit, "alice", map[string]any{"minutes": 20}, "u0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("ok", false))
		Expect(f.limits).To(BeEmpty())
		got = read(rt, tools.ToolSetStartLimit, "root", map[string]any{"minutes": 20}, "r0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("ok", true))
		Expect(f.limits).To(Equal([]time.Duration{20 * time.Minute}))
		Expect(f.reset).To(BeZero())
		got = read(rt, tools.ToolStatus, "root", map[string]any{}, "r0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("startLimit", HaveKeyWithValue("minutes", BeNumerically("==", 10))))
		got = read(rt, tools.ToolStatus, "alice", map[string]any{}, "u0123456789abcdef")
		Expect(got).NotTo(HaveKey("startLimit"))
		f.err = backends.ErrStartLimit
		got = read(rt, tools.ToolSetStartLimit, "root", map[string]any{"minutes": 99}, "r0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("error", backends.ErrStartLimit.Error()))
	})

	It("lets only an administrator set the sharing of files, and keeps the sandboxes", func() {
		f := &fakeSettings{st: backends.Status{SharedBase: backends.SharedBaseStatus{Supported: true}}}
		rt := tools.New(&fakeRunner{}, f, fakeAdmin{"r0123456789abcdef": true})
		got := read(rt, tools.ToolSetSharedBase, "alice", map[string]any{"enabled": true}, "u0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("ok", false))
		got = read(rt, tools.ToolSetSharedBase, "root", map[string]any{}, "r0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("ok", false))
		Expect(f.shared).To(BeEmpty())
		for _, on := range []bool{true, false} {
			got = read(rt, tools.ToolSetSharedBase, "root", map[string]any{"enabled": on}, "r0123456789abcdef")
			Expect(got).To(HaveKeyWithValue("ok", true))
		}
		Expect(f.shared).To(Equal([]bool{true, false}))
		Expect(f.reset).To(BeZero())
		got = read(rt, tools.ToolStatus, "root", map[string]any{}, "r0123456789abcdef")
		Expect(got).To(HaveKeyWithValue("sharedBase", HaveKeyWithValue("supported", true)))
		got = read(rt, tools.ToolStatus, "alice", map[string]any{}, "u0123456789abcdef")
		Expect(got).NotTo(HaveKey("sharedBase"))
	})

	It("runs a call as the user of the request in the conversation of the chat", func() {
		f := &fakeRunner{out: "hello\n"}
		out, err := act(f, env("bash", "alice", "conv1", map[string]any{"command": "echo hello"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(out["ok"]).To(Equal(true))
		Expect(out["output"]).To(Equal("hello\n"))
		Expect(f.got).NotTo(BeEmpty())
		r := f.got[0]
		Expect(r.User).To(Equal("alice"))
		Expect(r.Conversation).To(Equal("conv1"))
		Expect(r.Tool).To(Equal("bash"))
		Expect(r.Operation).To(Equal("t0123456789abcdef"))
		var args map[string]any
		_ = json.Unmarshal(r.Args, &args)
		Expect(args).NotTo(HaveKey("tool"), "want the model's arguments without the tool name")
		Expect(args["command"]).To(Equal("echo hello"))
	})

	It("passes what the host decided for the call, and keeps it out of the arguments", func() {
		f := &fakeRunner{out: "ok"}
		_, err := act(f, env("bash", "alice", "conv1", map[string]any{"command": "ffmpeg -version",
			"execution": map[string]any{"profile": "media", "pin": true, "memoryMiB": 1024, "diskMiB": 2048}}))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.got).To(HaveLen(1))
		Expect(f.got[0].Call).To(Equal(sandbox.CallOptions{Profile: "media", Pin: true, MemoryMiB: 1024, DiskMiB: 2048}))
		Expect(string(f.got[0].Args)).NotTo(ContainSubstring("execution"))
		Expect(string(f.got[0].Args)).To(ContainSubstring("ffmpeg"))
	})

	It("passes the work folder the host named to the runner", func() {
		f := &fakeRunner{out: "ok"}
		const work = "/workspace/home/Chats/2026-10-18 Café · Q1/work"
		_, err := act(f, env("bash", "alice", "conv1", map[string]any{"command": "pwd", "execution": map[string]any{"workDir": work}}))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.got[0].Call).To(Equal(sandbox.CallOptions{WorkDir: work}))
		Expect(string(f.got[0].Args)).NotTo(ContainSubstring("workDir"))
	})

	It("runs with no options when the host sent none, and refuses options it cannot read", func() {
		f := &fakeRunner{}
		_, err := act(f, env("bash", "alice", "conv1", map[string]any{"command": "x"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(f.got[0].Call).To(Equal(sandbox.CallOptions{}))
		_, err = act(f, env("bash", "alice", "conv1", map[string]any{"command": "x", "execution": "media"}))
		Expect(err).To(HaveOccurred())
		Expect(f.got).To(HaveLen(1), "a call with unreadable options ran")
	})

	It("tells in the status the image of each profile and whether the chat can restart on a newer one", func() {
		set := &fakeProfileSettings{
			fakeSettings: fakeSettings{st: backends.Status{Active: "kvm"}},
			states:       []profiles.State{{ID: "base", Phase: profiles.PhaseReady}, {ID: "media", Phase: profiles.PhasePulling, Percent: 40}},
			chats:        map[string][2]string{"alice/c1": {"media", "reg/media@sha256:old"}},
			current:      map[string]string{"media": "reg/media@sha256:new"},
		}
		rt := tools.New(&fakeRunner{}, set, fakeAdmin{})
		out := read(rt, "status", "alice", map[string]any{"conversation": "c1"}, "opstatus0001")
		ps, _ := out["profiles"].([]any)
		Expect(ps).To(HaveLen(2))
		Expect(ps[1].(map[string]any)["percent"]).To(BeEquivalentTo(40))
		Expect(out["chat"]).To(Equal(map[string]any{"profile": "media", "newerImage": true}))
		other := read(rt, "status", "bob", map[string]any{"conversation": "c1"}, "opstatus0002")
		Expect(other).NotTo(HaveKey("chat"), "the sandbox of another user's chat is not shown")
		none := read(rt, "status", "alice", map[string]any{}, "opstatus0003")
		Expect(none).NotTo(HaveKey("chat"))
	})

	It("refuses a call without a conversation and runs nothing", func() {
		f := &fakeRunner{}
		_, err := act(f, env("bash", "alice", "", map[string]any{"command": "x"}))
		Expect(err).To(HaveOccurred(), "a call without a conversation was served")
		Expect(f.got).To(BeEmpty(), "the runner was called")
	})

	It("answers what the model can fix and reports an outage as an error", func() {
		for name, err := range map[string]error{
			"invalid":   runner.ErrInvalid,
			"busy":      runner.ErrBusy,
			"tool said": errors.New("not a file: nope.txt"),
		} {
			out, e := act(&fakeRunner{err: err}, env("bash", "alice", "conv1", map[string]any{"command": "cat nope.txt"}))
			Expect(e).NotTo(HaveOccurred(), name)
			Expect(out["ok"]).To(Equal(false), "%s: want an ok:false answer with the reason: %v", name, out)
			Expect(out["error"]).NotTo(BeEmpty(), name)
		}
		for name, err := range map[string]error{"canceled": context.Canceled, "deadline": context.DeadlineExceeded} {
			_, e := act(&fakeRunner{err: err}, env("bash", "alice", "conv1", map[string]any{"command": "x"}))
			Expect(e).To(HaveOccurred(), "%s: a stopped turn was reported as an answer", name)
		}
	})

	It("serves the tools on the act path only", func() {
		rt := tools.New(&fakeRunner{}, nil, nil)
		e := env("bash", "alice", "conv1", map[string]any{"command": "x"})
		_, err := rt.Read(context.Background(), e)
		Expect(err).To(HaveOccurred(), "Read served a sandbox tool")
		_, err = act(&fakeRunner{}, env("rm-rf", "alice", "conv1", map[string]any{}))
		Expect(err).To(HaveOccurred(), "an unknown tool was served")
	})

	It("bounds an answer", func() {
		big := strings.Repeat("x", 200<<10)
		out, err := act(&fakeRunner{out: big}, env("bash", "alice", "conv1", map[string]any{"command": "x"}))
		Expect(err).NotTo(HaveOccurred())
		s, _ := out["output"].(string)
		Expect(len(s)).To(BeNumerically("<=", 70<<10))
	})

	// The Sandbox isolates execution only: reading and changing files are the
	// chat's own file tools. Its bash replaces the chat's built-in bash.
	It("offers bash and the settings tools only, and bash shadows the built-in", func() {
		Expect(tools.Tools).To(Equal([]string{"bash"}))
		Expect(tools.Declared()).To(Equal([]string{"bash", "execution-status", "status", "set-backend", "confirm-host", "set-start-limit", "set-shared-base", "job", "prepare-profile", "tool-progress"}))
		for _, d := range tools.Definitions() {
			if d.Name == "bash" {
				Expect(d.Shadows).To(Equal("bash"))
				Expect(contract.Replaceable(d.Shadows)).To(BeTrue())
			} else {
				Expect(d.Shadows).To(BeEmpty(), "%s keeps its add-on name", d.Name)
			}
		}
		for _, gone := range []string{"read", "write", "edit", "glob", "grep"} {
			_, err := act(&fakeRunner{}, env(gone, "alice", "conv1", map[string]any{"path": "a"}))
			Expect(err).To(HaveOccurred(), "%s is still served", gone)
		}
	})

	// The host stops an action call at ActTimeout. A bash call that may run as
	// long must still leave time to commit its files and to answer.
	It("ends a bash call before the action call does", func() {
		Expect(tools.MaxTimeout + time.Minute).To(BeNumerically("<=", contract.ActTimeout))
	})

	It("tells the model about curl, the proxy and the web tools in the bash description", func() {
		d := tools.NetworkNote
		for _, want := range []string{"curl", "pip", "git", "proxy", "web_fetch", "web_search", "do not get around it"} {
			Expect(d).To(ContainSubstring(want))
		}
	})

	// The cap on a tool description is a hard limit of the manifest. The tool
	// list of the guest goes into the Commands block of the prompt, not into the description.
	It("keeps the bash description inside the cap and the tool list out of it", func() {
		for _, d := range tools.Definitions() {
			Expect(len(d.Description)).To(BeNumerically("<=", contract.MaxToolDescriptionLen), "%s", d.Name)
		}
	})

	It("tells the model where helper files go in a bash description that fits the manifest", func() {
		var bash *contract.ToolDefinition
		for _, d := range tools.Definitions() {
			if d.Name == "bash" {
				bash = &d
			}
		}
		Expect(bash).NotTo(BeNil())
		Expect(bash.Description).To(ContainSubstring(workfiles.ShellHintShort))
		Expect(len(bash.Description)).To(BeNumerically("<=", contract.MaxToolDescriptionLen))
	})

	It("declares the tools of the runtime in the manifest", func() {
		const path = "../../manifest.json"
		raw, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		var doc map[string]any
		_ = json.Unmarshal(raw, &doc)
		caps := doc["capabilities"].(map[string]any)
		if os.Getenv("UPDATE_MANIFEST") == "1" {
			caps["tools"] = tools.Declared()
			caps["toolDefinitions"] = tools.Definitions()
			caps["actions"] = true
			out, _ := json.MarshalIndent(doc, "", "  ")
			raw = append(out, '\n')
			Expect(os.WriteFile(path, raw, 0o644)).To(Succeed())
		}
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred(), "the manifest does not parse")
		Expect(m.Capabilities.Tools).To(Equal(tools.Declared()))
		Expect(m.Capabilities.Actions).To(BeTrue())
		// The host draws the network of the commands and the bash row on the
		// add-on's own page, with the default grant of egress.check.
		Expect(m.Capabilities.UI.Controls).To(Equal([]string{contract.ControlNetworkPolicy, contract.ControlToolProviders, contract.ControlSandboxProfiles}))
		Expect(contract.EntitledControls(m, []string{"workspace.", "egress."})).To(Equal(m.Capabilities.UI.Controls))
		// Selection preparation needs feature level 13, the UI glyph 14,
		// data.cache (the folders a backup leaves out) 20, and profiles an
		// administrator adds 22. The portable exclusion requires level 39
		// because a file backup cannot move live guests and host mounts.
		Expect(m.Capabilities.ExecutionProvider).To(Equal(tools.ExecutionProvider()))
		Expect(m.Data).NotTo(BeNil())
		Expect(m.Data.Portable).NotTo(BeNil())
		Expect(m.Data.Portable.Unsupported).NotTo(BeEmpty())
		Expect(m.RequiredFeatureLevel()).To(Equal(contract.PortableFeatureLevel))
		Expect(tools.Execution().CustomProfiles).To(BeTrue())
		want := tools.Definitions()
		Expect(m.Capabilities.ToolDefinitions).To(HaveLen(len(want)))
		for i, d := range m.Capabilities.ToolDefinitions {
			var a, b any
			_ = json.Unmarshal(d.InputSchema, &a)
			_ = json.Unmarshal(want[i].InputSchema, &b)
			Expect(d.Name).To(Equal(want[i].Name), "definition %s differs from the runtime", d.Name)
			Expect(d.Kind).To(Equal(want[i].Kind), "definition %s differs from the runtime", d.Name)
			Expect(d.Description).To(Equal(want[i].Description), "definition %s differs from the runtime", d.Name)
			Expect(d.UIOnly).To(Equal(want[i].UIOnly), "definition %s differs from the runtime", d.Name)
			Expect(d.Shadows).To(Equal(want[i].Shadows), "definition %s differs from the runtime", d.Name)
			Expect(d.Preparation).To(Equal(want[i].Preparation))
			Expect(d.Execution).To(Equal(want[i].Execution), "definition %s differs from the runtime", d.Name)
			Expect(a).To(Equal(b), "definition %s differs from the runtime", d.Name)
			Expect(contract.ValidateToolSchema(d.InputSchema, d.Kind)).To(Succeed(), "schema of %s", d.Name)
		}
		for _, d := range want {
			switch d.Name {
			case "status":
				Expect(d.Kind).To(Equal(contract.ToolKindRead), "status must be a read tool")
			case "job":
				Expect(d.Kind).To(Equal(contract.ToolKindAction), "job runs code as the user")
				Expect(d.UIOnly).To(BeTrue(), "no model calls the job tool")
			case "execution-status", "set-backend", "confirm-host", "set-start-limit", "set-shared-base", contract.ToolProgressTool:
				Expect(d.Kind).To(Equal(contract.ToolKindRead), "%s must be a read tool for the settings page only", d.Name)
				Expect(d.UIOnly).To(BeTrue(), "%s must be a read tool for the settings page only", d.Name)
			default:
				Expect(d.Kind).To(Equal(contract.ToolKindAction), "%s is not an action tool: code runs at once, as the user", d.Name)
			}
		}
	})

	It("lets anyone see whether code can run but only an admin see why", func() {
		set := &fakeSettings{st: backends.Status{Setting: backends.Auto, Active: "gvisor", Backends: []backends.BackendState{{Name: "kvm", Reason: "/dev/kvm: permission denied"}}}}
		rt := tools.New(&fakeRunner{}, set, fakeAdmin{"opadmin": true})
		user := read(rt, "status", "alice", map[string]any{}, "opuser")
		Expect(user["ok"]).To(Equal(true), "status for a user = %v", user)
		Expect(user["canRun"]).To(Equal(true), "status for a user = %v", user)
		Expect(user["active"]).To(Equal("gvisor"), "status for a user = %v", user)
		Expect(user).NotTo(HaveKey("backends"), "a user sees the details of the host")
		admin := read(rt, "status", "root", map[string]any{}, "opadmin")
		Expect(admin).To(HaveKey("backends"))
		Expect(admin["admin"]).To(Equal(true))
		none := tools.New(&fakeRunner{}, &fakeSettings{st: backends.Status{Setting: backends.Auto}}, fakeAdmin{})
		Expect(read(none, "status", "alice", map[string]any{}, "x1")["canRun"]).To(Equal(false), "no backend")
	})

	// The pull error of a custom profile names its image.
	It("shows the error of a custom profile image only to an administrator who asks with the host flag", func() {
		const secret = "the image pull failed: reg.example/tools@sha256:0000 not found"
		set := &fakeProfileSettings{
			fakeSettings: fakeSettings{st: backends.Status{Active: "kvm"}},
			states: []profiles.State{
				{ID: "media", Phase: profiles.PhaseFailed, Error: "release pull failed"},
				{ID: "tools", Phase: profiles.PhaseFailed, Error: secret, Rev: "0123"},
				{ID: "other", Phase: profiles.PhaseReady, Rev: "4567"},
			},
		}
		rt := tools.New(&fakeRunner{}, set, fakeAdmin{"opadmin": true})
		errorsOf := func(op string, args ...any) []any {
			in := map[string]any{}
			if len(args) == 2 {
				in[args[0].(string)] = args[1]
			}
			var out []any
			for _, p := range read(rt, "status", "alice", in, op)["profiles"].([]any) {
				out = append(out, p.(map[string]any)["error"])
			}
			return out
		}
		hidden := []any{"release pull failed", "its image could not be prepared", nil}
		Expect(errorsOf("opuser")).To(Equal(hidden))
		Expect(errorsOf("opuser", "hostImageErrors", true)).To(Equal(hidden))
		// A model in an administrator's chat sends no flag.
		Expect(errorsOf("opadmin")).To(Equal(hidden))
		Expect(errorsOf("opadmin", "conversation", "")).To(Equal(hidden))
		// Only the exact key and value: other spellings are not what the host sends.
		Expect(errorsOf("opadmin", "HostImageErrors", true)).To(Equal(hidden))
		Expect(errorsOf("opadmin", "hostImageErrors", "true")).To(Equal(hidden))
		Expect(errorsOf("opadmin", "hostImageErrors", true)).To(Equal([]any{"release pull failed", secret, nil}))
		// The adapter refuses an argument a schema does not declare, which is
		// what keeps a model from sending it.
		for _, d := range definitions() {
			Expect(string(d.InputSchema)).NotTo(ContainSubstring("hostImageErrors"), d.Name)
		}
		Expect(set.states[1].Error).To(Equal(secret), "the states of the add-on were changed")
	})

	It("lets only an admin change the backend, and the change resets the sandboxes", func() {
		set := &fakeSettings{}
		rt := tools.New(&fakeRunner{}, set, fakeAdmin{"opadmin": true})
		denied := read(rt, "set-backend", "alice", map[string]any{"backend": "host"}, "opuser")
		Expect(denied["ok"]).To(Equal(false), "a user changed the backend: %v", denied)
		Expect(set.set).To(BeEmpty(), "a user changed the backend")
		got := read(rt, "confirm-host", "alice", map[string]any{"phrase": backends.HostPhrase}, "opuser")
		Expect(got["ok"]).To(Equal(false), "a user confirmed the host: %v", got)
		Expect(set.phrases).To(BeEmpty(), "a user confirmed the host")
		ok := read(rt, "set-backend", "root", map[string]any{"backend": "gvisor"}, "opadmin")
		Expect(ok["ok"]).To(Equal(true), "admin set-backend = %v", ok)
		Expect(set.set).To(Equal([]backends.Setting{backends.GVisor}))
		Expect(set.reset).To(Equal(1))
		set.err = backends.ErrNotConfirmed
		bad := read(rt, "set-backend", "root", map[string]any{"backend": "host"}, "opadmin")
		Expect(bad["ok"]).To(Equal(false), "a refused change = %v", bad)
		Expect(set.reset).To(Equal(1), "a refused change must not reset")
		set.err = nil
		read(rt, "confirm-host", "root", map[string]any{"phrase": backends.HostPhrase}, "opadmin")
		Expect(set.phrases).To(Equal([]string{backends.HostPhrase}))
	})

	It("makes nobody an admin when the host does not tell who is", func() {
		set := &fakeSettings{}
		rt := tools.New(&fakeRunner{}, set, nil)
		got := read(rt, "set-backend", "root", map[string]any{"backend": "off"}, "op1")
		Expect(got["ok"]).To(Equal(false), "set-backend with no admin check = %v", got)
		Expect(set.set).To(BeEmpty())
	})

	It("answers the status tool when the model calls it with no arguments", func() {
		set := &fakeSettings{st: backends.Status{Setting: backends.Auto, Active: "gvisor"}}
		rt := tools.New(&fakeRunner{}, set, fakeAdmin{})
		e := env("status", "alice", "", map[string]any{})
		e.Request.Action = "read"
		e.Authority.Scope = "read"
		e.Request.OperationID = "opmodel0123456789"
		e.Request.Arguments = json.RawMessage(`{}`)
		res, err := rt.Read(context.Background(), e)
		Expect(err).NotTo(HaveOccurred(), "Read")
		var out map[string]any
		Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
		Expect(out["ok"]).To(Equal(true), "status = %v", out)
		Expect(out["canRun"]).To(Equal(true), "status = %v", out)
		Expect(out["active"]).To(Equal("gvisor"), "status = %v", out)
	})

	It("keeps the settings tools for the page only", func() {
		ui := map[string]bool{}
		for _, d := range tools.Definitions() {
			if d.UIOnly {
				ui[d.Name] = true
				if d.Name == tools.ToolJob || d.Name == tools.ToolPrepareProfile {
					// Only the host dispatches these actions.
					Expect(d.Kind).To(Equal(contract.ToolKindAction))
					continue
				}
				Expect(contract.IsResourceless(d)).To(BeTrue(), "%s names a resource", d.Name)
			}
		}
		Expect(ui[tools.ToolSetBackend]).To(BeTrue(), "page-only tools = %v", ui)
		Expect(ui[tools.ToolConfirmHost]).To(BeTrue(), "page-only tools = %v", ui)
		Expect(ui[tools.ToolPrepareProfile]).To(BeTrue())
		Expect(ui[tools.ToolStatus]).To(BeFalse(), "page-only tools = %v", ui)
	})

	It("destroys the sandboxes when the runtime closes", func() {
		c := &closingRunner{}
		rt, ok := tools.New(c, nil, nil).(interface{ Close(context.Context) error })
		Expect(ok).To(BeTrue(), "the runtime has no Close: the add-on cannot stop its sandboxes when the host goes away")
		Expect(rt.Close(context.Background())).To(Succeed())
		Expect(c.closed).To(Equal(1))
	})

	It("closes a runtime whose runner has no Close", func() {
		rt := tools.New(&fakeRunner{}, nil, nil).(interface{ Close(context.Context) error })
		Expect(rt.Close(context.Background())).To(Succeed())
	})
})

// definitions are the tools of the shipped manifest.
func definitions() []contract.ToolDefinition {
	raw, err := os.ReadFile("../../manifest.json")
	Expect(err).NotTo(HaveOccurred())
	m, err := contract.ParseManifest(raw)
	Expect(err).NotTo(HaveOccurred())
	return m.Capabilities.ToolDefinitions
}
