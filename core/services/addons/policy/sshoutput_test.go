package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/files"
	studiosession "github.com/mudler/LocalAI/core/services/studio/session"
	chatstore "github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type captureReply struct {
	*fixtureRuntime
	executions, opens int
	body              string
}

func (s *captureReply) Apply(_ context.Context, e contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	s.executions++
	if s.body == "" {
		s.body = "example"
	}
	payload, _ := json.Marshal(map[string]any{"source": "ssh", "untrusted": true, "data": map[string]any{"exitCode": 7, "stdout": s.body[:min(len(s.body), 32768)]}})
	return contract.Receipt{State: contract.ReceiptCommitted, OperationID: e.Request.OperationID, Revision: rev, Result: contract.Result{Payload: payload, Outputs: []contract.OutputDescription{{Name: "stdout.txt", MediaType: "text/plain", Handle: "secret-handle", Size: int64(len(s.body))}}}}, nil
}
func (s *captureReply) OpenOutput(_ context.Context, e contract.Envelope, id string) (io.ReadCloser, error) {
	Expect(e.Request.Credential).To(BeEmpty())
	Expect(e.Authority.Scope).To(Equal("output"))
	Expect(id).To(Equal("secret-handle"))
	s.opens++
	return io.NopCloser(strings.NewReader(s.body)), nil
}

var _ = DescribeTable("publish SSH output from an approved proposal", func(fail bool) {
	ctx := context.Background()
	host := "alice@fixture.local"
	rt := &captureReply{fixtureRuntime: newFixtureRuntime()}
	binding := hostops.Binding{Principal: "owner", ChatID: "original"}
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: shippedManifest("addons/ssh/manifest.json").Capabilities}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{host}, token: "alice:test-secret"}
		o.SaveOutput = func(_ context.Context, _ contract.Actor, b hostops.Binding, _ contract.OutputDescription, r io.Reader) (string, error) {
			Expect(b).To(Equal(binding))
			if fail {
				return "", io.ErrUnexpectedEOF
			}
			body, e := io.ReadAll(r)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(body)).To(Equal("example"))
			return "/workspace/output/fixture/stdout.txt", nil
		}
	})
	DeferCleanup(f.close)
	p, e := f.broker.Propose(hostops.WithBinding(ctx, binding), named("owner"), contract.Request{AddonID: "ssh", OperationID: "run-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"run","command":"fixture","host":"alice@fixture.local"}`)})
	Expect(e).NotTo(HaveOccurred())
	Expect(p.AwaitsPerson).To(BeTrue())
	for attempt := range 2 {
		person := named("owner")
		person.CredentialID = "session:owner"
		rc, e := f.broker.ConfirmBound(hostops.WithBinding(ctx, binding), person, p.ID, p.Digest)
		Expect(e).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
		if attempt == 0 {
			Expect(string(rc.Result.Payload)).To(ContainSubstring(`"stdout":"example"`))
		} else {
			Expect(string(rc.Result.Payload)).NotTo(ContainSubstring("example"))
		}
		disk, e := os.ReadFile(filepath.Join(f.dir, "proposals", proposalFileName))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(disk)).NotTo(ContainSubstring("example"))
		for _, outside := range []context.Context{ctx, hostops.WithBinding(ctx, hostops.Binding{Principal: "owner", ChatID: "other"})} {
			got, e := f.broker.Get(outside, person, p.ID)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(got.Receipt.Result.Payload)).NotTo(Or(ContainSubstring("example"), ContainSubstring("stdoutPath")))
			again, e := f.broker.ConfirmBound(outside, person, p.ID, p.Digest)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(again.Result.Payload)).NotTo(Or(ContainSubstring("example"), ContainSubstring("stdoutPath")))
		}
		Expect(rc.Result.Outputs).To(BeEmpty())
		Expect(string(rc.Result.Payload)).To(ContainSubstring(`"exitCode":7`))
		if fail {
			Expect(string(rc.Result.Payload)).NotTo(ContainSubstring("stdoutPath"))
			Expect(string(rc.Result.Payload)).To(ContainSubstring("unavailable"))
		} else {
			Expect(string(rc.Result.Payload)).To(ContainSubstring("stdoutPath"))
		}
	}
	// Simulate a pre-fix receipt on disk and verify startup compaction.
	Expect(f.broker.store.mutate(func(d *proposalDocument) error {
		d.Proposals[p.ID].Receipt.Result.Payload = json.RawMessage(`{"data":{"exitCode":7,"stderr":"old-preview-marker"}}`)
		return nil
	})).To(Succeed())
	f = f.restart()
	disk, e := os.ReadFile(filepath.Join(f.dir, "proposals", proposalFileName))
	Expect(e).NotTo(HaveOccurred())
	Expect(string(disk)).NotTo(ContainSubstring("old-preview-marker"))
	Expect(rt.executions).To(Equal(1))
	Expect(rt.opens).To(Equal(1))
}, Entry("verified transfer", false), Entry("failed transfer", true))

// Only discovery and the remote runtime are fixtures. The chat adapter,
// proposal gateway, broker, output transfer, sizing, workspace and read_file
// are production code. No test creates a file or supplies a path to the model.
type sshDiscovery struct {
	*gateway.Gateway
	app apps.App
}

func (s sshDiscovery) Apps(context.Context, contract.Actor) (apps.List, error) {
	return apps.List{Apps: []apps.App{s.app}}, nil
}

var _ = It("reads the published path from the bounded SSH chat tool result", func() {
	ctx := context.Background()
	actor := workspace.Actor{Principal: "owner", ChatID: "conv-ssh"}
	bs, e := blob.NewFS(GinkgoT().TempDir())
	Expect(e).NotTo(HaveOccurred())
	ws, e := jsonstore.New("", bs, jsonstore.Options{Admin: files.AdminPrincipal})
	Expect(e).NotTo(HaveOccurred())
	fs := files.New(ws)
	chats, e := chatstore.NewJSON("")
	Expect(e).NotTo(HaveOccurred())
	Expect(chats.CreateChat(ctx, studiosession.ChatRecord{Principal: actor.Principal, ID: actor.ChatID})).To(Succeed())
	fs.SetOutputStore(chats)
	Expect(fs.EnsureHome(ctx, actor.Principal)).To(Succeed())
	caps := shippedManifest("addons/ssh/manifest.json").Capabilities
	rt := &captureReply{fixtureRuntime: newFixtureRuntime(), body: "FIRST" + strings.Repeat("q", (3<<20)-9) + "LAST"}
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: caps}
		o.Credentials = &bindingSource{mode: gateway.WriteAuto, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.ConfirmCredential = func(a contract.Actor) bool { return a.CredentialID == "chats" }
		o.SaveOutput = func(ctx context.Context, a contract.Actor, b hostops.Binding, o contract.OutputDescription, r io.Reader) (string, error) {
			Expect(b.Principal).To(Equal(a.UserID))
			return fs.SaveOutput(ctx, workspace.Actor{Principal: b.Principal, ChatID: b.ChatID}, o.Name, o.Size, r)
		}
	})
	DeferCleanup(f.close)
	g := &gateway.Gateway{Proposals: f.broker.Gateway(), Revalidate: f.accounts.check}
	adapter := addontools.NewChatToolAdapter(sshDiscovery{g, apps.App{ID: "ssh", Enabled: true, Generation: 1, State: "running", Tools: caps.Tools, ToolDefinitions: caps.ToolDefinitions, Credentialed: true, ResourceArgument: "host"}})
	result, e := adapter.ExecuteChat(ctx, chat("owner"), addontools.NewChatCall(actor.Principal, actor.ChatID), "addon__ssh__run", json.RawMessage(`{"host":"owner@fixture","command":"fixture"}`))
	Expect(e).NotTo(HaveOccurred())
	wire := result.JSON()
	Expect(len(wire)).To(BeNumerically("<=", 2048))
	var doc struct {
		Applied struct {
			Result struct {
				Data struct {
					StdoutPath                 string
					StdoutSavedBytes, ExitCode int
				}
			}
		}
	}
	Expect(json.Unmarshal([]byte(wire), &doc)).To(Succeed())
	d := doc.Applied.Result.Data
	Expect(d.ExitCode).To(Equal(7))
	Expect(d.StdoutSavedBytes).To(Equal(len(rt.body)))
	Expect(d.StdoutPath).NotTo(BeEmpty())
	view, e := studiosession.BuildView(ctx, ws, actor, studiosession.HomePath(actor.Principal), "", nil, slog.New(slog.DiscardHandler))
	Expect(e).NotTo(HaveOccurred())
	access, e := studiosession.NewAccess(actor, view)
	Expect(e).NotTo(HaveOccurred())
	var read studiosession.Tool
	for _, tool := range fs.Tools(access) {
		if tool.Name == "read_file" {
			read = tool
		}
	}
	var got strings.Builder
	for got.Len() < d.StdoutSavedBytes {
		raw, _ := json.Marshal(map[string]any{"path": d.StdoutPath, "byteOffset": got.Len()})
		page, e := read.Run(ctx, raw)
		Expect(e).NotTo(HaveOccurred())
		chunk, next, more := strings.Cut(page, "\n[continue with byteOffset ")
		got.WriteString(chunk)
		if !more {
			break
		}
		Expect(next).To(Equal(fmt.Sprintf("%d]", got.Len())))
	}
	Expect(got.String() == rt.body).To(BeTrue())
	Expect(rt.executions).To(Equal(1))
	Expect(rt.opens).To(Equal(1))
})

var _ = It("routes an unbound browser approval to the proposing chat once across lost ack and replay", func() {
	ctx := context.Background()
	chats, err := chatstore.NewJSON(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	b := hostops.Binding{Principal: "owner", ChatID: "source-chat"}
	Expect(chats.CreateChat(ctx, studiosession.ChatRecord{Principal: b.Principal, ID: b.ChatID})).To(Succeed())
	rt := &captureReply{fixtureRuntime: newFixtureRuntime(), body: "private browser result"}
	lost := true
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: shippedManifest("addons/ssh/manifest.json").Capabilities}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.DeliverSSH = func(ctx context.Context, a contract.Actor, chat hostops.Binding, op string, payload json.RawMessage) error {
			Expect(chat).To(Equal(b))
			err := chats.AppendSSHOnce(ctx, a.UserID, chat.ChatID, op, addontools.HeldSSHResult(op, payload))
			if lost {
				lost = false
				Expect(err).NotTo(HaveOccurred())
				return io.ErrUnexpectedEOF
			}
			return err
		}
	})
	DeferCleanup(f.close)
	p, e := f.broker.Propose(hostops.WithBinding(ctx, b), named("owner"), contract.Request{AddonID: "ssh", OperationID: "run-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"run","command":"fixture","host":"owner@fixture"}`)})
	Expect(e).NotTo(HaveOccurred())
	person := named("owner")
	person.CredentialID = "session:owner"
	_, err = f.broker.Gateway().Confirm(ctx, person, p.ID, p.Digest)
	Expect(err).To(HaveOccurred())
	f = f.restart()
	for range 2 {
		view, err := f.broker.Gateway().Confirm(ctx, person, p.ID, p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(view.Receipt.Result.Payload)).NotTo(ContainSubstring(rt.body))
	}
	entries, e := chats.Entries(ctx, b.ChatID, 0, 10)
	Expect(e).NotTo(HaveOccurred())
	Expect(entries).To(HaveLen(1))
	Expect(entries[0].Text).To(ContainSubstring(rt.body))
	Expect(rt.executions).To(Equal(1))
})

// Stop immediately after publishing Executing. If recovery reaches the runtime,
// its receipt waits until the remote command commits, then returns only status.
// This models a slow lookup started before dispatch (without scheduling sleeps).
type racingSSHRuntime struct {
	*captureReply
	lookup    chan struct{}
	committed chan struct{}
}

func (r *racingSSHRuntime) Receipt(ctx context.Context, id string) (contract.Receipt, error) {
	close(r.lookup)
	select {
	case <-r.committed:
		return contract.Receipt{State: contract.ReceiptCommitted, OperationID: id, Result: contract.Result{Payload: json.RawMessage(`{"data":{"exitCode":7}}`)}}, nil
	case <-ctx.Done():
		return contract.Receipt{}, ctx.Err()
	}
}

var _ = It("keeps reconciliation out of the browser delivery handoff", func() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rt := &racingSSHRuntime{captureReply: &captureReply{fixtureRuntime: newFixtureRuntime(), body: "full preview"}, lookup: make(chan struct{}), committed: make(chan struct{})}
	published, dispatch, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	deliveries := make(chan string, 2)
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: shippedManifest("addons/ssh/manifest.json").Capabilities}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.DeliverSSH = func(_ context.Context, _ contract.Actor, _ hostops.Binding, _ string, payload json.RawMessage) error {
			deliveries <- string(payload)
			return nil
		}
	})
	DeferCleanup(f.close)
	p, err := f.broker.Propose(hostops.WithBinding(ctx, hostops.Binding{Principal: "owner", ChatID: "source-chat"}), named("owner"), contract.Request{AddonID: "ssh", OperationID: "run-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"run","command":"fixture","host":"owner@fixture"}`)})
	Expect(err).NotTo(HaveOccurred())
	f.broker.hooks.afterExecuting = func(string) {
		close(published)
		select {
		case <-dispatch:
		case <-ctx.Done():
		}
	}
	f.broker.hooks.afterApply = func(string) {
		close(rt.committed)
		select {
		case <-finish:
		case <-ctx.Done():
		}
	}
	confirmed := make(chan error, 1)
	go func() {
		defer GinkgoRecover()
		_, e := f.broker.ConfirmBound(ctx, session("owner"), p.ID, p.Digest)
		confirmed <- e
	}()
	select {
	case <-published:
	case <-ctx.Done():
		Fail("confirmation did not publish Executing")
	}
	recovered := make(chan error, 1)
	go func() { _, e := f.broker.Reconcile(ctx, p.ID); recovered <- e }()
	var recoveryErr error
	select {
	case <-rt.lookup:
		close(dispatch)
		select {
		case recoveryErr = <-recovered:
		case <-ctx.Done():
			Fail("receipt did not return after commit")
		}
	case recoveryErr = <-recovered:
		close(dispatch)
	case <-ctx.Done():
		Fail("reconciler stalled")
	}
	close(finish)
	Eventually(confirmed).Should(Receive(BeNil()))
	Expect(recoveryErr).To(MatchError(ErrUnavailable))
	Expect(deliveries).To(HaveLen(1))
	Expect(<-deliveries).To(ContainSubstring(rt.body))
	Expect(rt.executions).To(Equal(1))
})
