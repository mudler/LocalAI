package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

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
)

func reportCaps() contract.Capabilities {
	return contract.Capabilities{Tools: []string{"generate"}, Credentials: []contract.CredentialSlot{{ID: "token", Title: "Token", Kind: contract.CredentialKindToken, ResourceArgument: "host"}}, ToolDefinitions: []contract.ToolDefinition{{Name: "generate", Description: "Create a report", Kind: contract.ToolKindWrite, ChatOutputs: true, InputSchema: json.RawMessage(`{"type":"object","properties":{"host":{"type":"string"},"command":{"type":"string"}},"required":["host","command"],"additionalProperties":false}`)}}}
}

type captureReply struct {
	*fixtureRuntime
	executions, opens int
	body              string
	largeUndoPayload  bool
}

func (s *captureReply) Apply(_ context.Context, e contract.Envelope, rev contract.Revision) (contract.Receipt, error) {
	s.executions++
	if s.body == "" {
		s.body = "example"
	}
	payload, _ := json.Marshal(map[string]string{"format": "quarterly"})
	if s.largeUndoPayload {
		payload, _ = json.Marshal(map[string]any{"padding": strings.Repeat("q", (1<<20)-200), "undo": contract.UndoNote{Available: true, ID: "change-one", Summary: "Remove report"}})
	}
	return contract.Receipt{State: contract.ReceiptCommitted, OperationID: e.Request.OperationID, Revision: rev, Result: contract.Result{Status: json.RawMessage(`{"rows":7}`), Payload: payload, Outputs: []contract.OutputDescription{{Name: "report.txt", MediaType: "text/plain", Handle: "secret-handle", Preview: s.body[:min(len(s.body), 2048)], Size: int64(len(s.body))}}}}, nil
}
func (s *captureReply) OpenOutput(_ context.Context, e contract.Envelope, id string) (io.ReadCloser, error) {
	Expect(e.Request.Credential).To(BeEmpty())
	Expect(e.Authority.Scope).To(Equal("output"))
	Expect(id).To(Equal("secret-handle"))
	s.opens++
	return io.NopCloser(strings.NewReader(s.body)), nil
}

var _ = DescribeTable("publish report output from an approved proposal", func(fail bool) {
	ctx := context.Background()
	host := "alice@fixture.local"
	rt := &captureReply{fixtureRuntime: newFixtureRuntime()}
	binding := hostops.Binding{Principal: "owner", ChatID: "original"}
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: reportCaps()}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{host}, token: "alice:test-secret"}
		o.SaveOutput = func(_ context.Context, _ contract.Actor, b hostops.Binding, _ contract.OutputDescription, r io.Reader) (string, error) {
			Expect(b).To(Equal(binding))
			if fail {
				return "", io.ErrUnexpectedEOF
			}
			body, e := io.ReadAll(r)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(body)).To(Equal("example"))
			return "/workspace/output/fixture/report.txt", nil
		}
	})
	DeferCleanup(f.close)
	p, e := f.broker.Propose(hostops.WithBinding(ctx, binding), named("owner"), contract.Request{AddonID: "reports", OperationID: "run-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"generate","command":"fixture","host":"alice@fixture.local"}`)})
	Expect(e).NotTo(HaveOccurred())
	Expect(p.AwaitsPerson).To(BeTrue())
	for attempt := range 2 {
		person := named("owner")
		person.CredentialID = "session:owner"
		rc, e := f.broker.ConfirmBound(hostops.WithBinding(ctx, binding), person, p.ID, p.Digest)
		Expect(e).NotTo(HaveOccurred())
		Expect(rc.State).To(Equal(contract.ReceiptCommitted))
		if attempt == 0 {
			Expect(string(rc.Result.Payload)).To(ContainSubstring(`"preview":"example"`))
		} else {
			Expect(string(rc.Result.Payload)).NotTo(ContainSubstring("example"))
		}
		disk, e := os.ReadFile(filepath.Join(f.dir, "proposals", proposalFileName))
		Expect(e).NotTo(HaveOccurred())
		Expect(string(disk)).NotTo(ContainSubstring("example"))
		for _, outside := range []context.Context{ctx, hostops.WithBinding(ctx, hostops.Binding{Principal: "owner", ChatID: "other"})} {
			got, e := f.broker.Get(outside, person, p.ID)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(got.Receipt.Result.Payload)).NotTo(Or(ContainSubstring("example"), ContainSubstring(`"path":`)))
			again, e := f.broker.ConfirmBound(outside, person, p.ID, p.Digest)
			Expect(e).NotTo(HaveOccurred())
			Expect(string(again.Result.Payload)).NotTo(Or(ContainSubstring("example"), ContainSubstring(`"path":`)))
		}
		Expect(rc.Result.Outputs).To(BeEmpty())
		Expect(string(rc.Result.Payload)).To(ContainSubstring(`"rows":7`))
		if fail {
			Expect(string(rc.Result.Payload)).NotTo(ContainSubstring(`"path":`))
			Expect(string(rc.Result.Payload)).To(ContainSubstring("unavailable"))
		} else {
			Expect(string(rc.Result.Payload)).To(ContainSubstring(`"path":`))
		}
	}
	// Simulate a pre-fix receipt on disk and verify startup compaction.
	Expect(f.broker.store.mutate(func(d *proposalDocument) error {
		d.Proposals[p.ID].Receipt.Result.Payload = json.RawMessage(`{"payload":{"draft":"old-preview-marker"}}`)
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
type reportDiscovery struct {
	*gateway.Gateway
	app apps.App
}

func (s reportDiscovery) Apps(context.Context, contract.Actor) (apps.List, error) {
	return apps.List{Apps: []apps.App{s.app}}, nil
}

var _ = DescribeTable("reads the published path from the bounded report chat tool result", func(mode string) {
	ctx := context.Background()
	actor := workspace.Actor{Principal: "owner", ChatID: "conv-report"}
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
	caps := reportCaps()
	rt := &captureReply{fixtureRuntime: newFixtureRuntime(), largeUndoPayload: true, body: "FIRST" + strings.Repeat("q", (3<<20)-9) + "LAST"}
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: caps}
		o.Credentials = &bindingSource{mode: mode, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.ConfirmCredential = func(a contract.Actor) bool { return a.CredentialID == "chats" }
		o.SaveOutput = func(ctx context.Context, a contract.Actor, b hostops.Binding, o contract.OutputDescription, r io.Reader) (string, error) {
			Expect(b.Principal).To(Equal(a.UserID))
			return fs.SaveOutput(ctx, workspace.Actor{Principal: b.Principal, ChatID: b.ChatID}, o.Name, o.Size, r)
		}
	})
	DeferCleanup(f.close)
	g := &gateway.Gateway{Proposals: f.broker.Gateway(), Revalidate: f.accounts.check}
	adapter := addontools.NewChatToolAdapter(reportDiscovery{g, apps.App{ID: "reports", Enabled: true, Generation: 1, State: "running", Tools: caps.Tools, ToolDefinitions: caps.ToolDefinitions, Credentialed: true, ResourceArgument: "host"}})
	result, e := adapter.ExecuteChat(ctx, chat("owner"), addontools.NewChatCall(actor.Principal, actor.ChatID), "addon__reports__generate", json.RawMessage(`{"host":"owner@fixture","command":"fixture"}`))
	Expect(e).NotTo(HaveOccurred())
	wire := result.JSON()
	if mode == gateway.WritePropose {
		Expect(result.Proposal).NotTo(BeNil())
		Expect(rt.executions).To(BeZero())
		p := result.Proposal
		b := hostops.Binding{Principal: actor.Principal, ChatID: actor.ChatID}
		done, err := g.ConfirmProposal(gateway.WithChatConfirmed(hostops.WithBinding(ctx, b)), chat(actor.Principal), p.ID, p.Digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(done.State).To(Equal(gateway.ProposalApplied))
		tool, ok := gateway.NamedTool(done.Arguments)
		Expect(ok).To(BeTrue())
		wire = addontools.HeldOutputResult(ctx, done.AddonID, tool, done.ID, done.ResourceID, done.Receipt.Result.Payload)
	}
	Expect(len(wire)).To(BeNumerically("<=", 2048))
	var doc struct {
		Applied struct {
			Result                     gateway.ChatOutputResult
			Undoable                   bool
			ChangeID, ResourceID, Undo string
		}
	}
	Expect(json.Unmarshal([]byte(wire), &doc)).To(Succeed())
	Expect(doc.Applied.Result.Files).To(HaveLen(1))
	Expect(doc.Applied.Undoable).To(BeTrue())
	Expect(doc.Applied.ChangeID).To(Equal("change-one"))
	Expect(doc.Applied.ResourceID).NotTo(BeEmpty())
	Expect(doc.Applied.Undo).To(Equal("Remove report"))
	Expect(doc.Applied.Result.PayloadOmitted).To(BeTrue())
	file := doc.Applied.Result.Files[0]
	Expect(file.Name).To(Equal("report.txt"))
	Expect(file.SavedBytes).To(Equal(int64(len(rt.body))))
	Expect(file.Path).NotTo(BeEmpty())
	Expect(string(doc.Applied.Result.Status)).To(MatchJSON(`{"rows":7}`))
	Expect(wire).NotTo(ContainSubstring("secret-handle"))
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
	for int64(got.Len()) < file.SavedBytes {
		raw, _ := json.Marshal(map[string]any{"path": file.Path, "byteOffset": got.Len()})
		page, e := read.Run(ctx, raw)
		Expect(e).NotTo(HaveOccurred())
		chunk, next, more := strings.Cut(page, "\n[continue with byteOffset ")
		got.WriteString(chunk)
		if !more {
			break
		}
		Expect(next).To(Equal(fmt.Sprintf("%d]", got.Len())))
	}
	// The cross-language acceptance run feeds the actual serialized tool result to
	// the same parser and link builder as ChangeNote, then serves that reference.
	if os.Getenv("TEST_OUTPUT_CARD") == "1" {
		cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", `import fs from 'node:fs'; import {addonChange,outputDownloadPath} from './src/utils/addonChange.js';const wire=fs.readFileSync(0,'utf8');const card=addonChange('addon__reports__generate: confirmed\n'+wire);process.stdout.write(outputDownloadPath('conv-report',card.files[0]))`)
		cmd.Dir = "../../../http/react-ui"
		cmd.Stdin = strings.NewReader(wire)
		link, e := cmd.CombinedOutput()
		Expect(e).NotTo(HaveOccurred(), string(link))
		prefix := "/api/chats/" + actor.ChatID + "/output/"
		Expect(string(link)).To(HavePrefix(prefix))
		path := files.OutputPrefix + strings.TrimPrefix(string(link), prefix)
		w := httptest.NewRecorder()
		Expect(fs.DownloadOutput(ctx, actor, path, w)).To(Succeed())
		Expect(w.Header().Get("Content-Disposition")).To(Equal(`attachment; filename="report.txt"`))
		Expect(w.Header().Get("Content-Type")).To(Equal("application/octet-stream"))
		Expect(w.Body.String() == rt.body).To(BeTrue())
		foreign := actor
		foreign.ChatID = "other"
		Expect(fs.DownloadOutput(ctx, foreign, path, httptest.NewRecorder())).NotTo(Succeed())
	}
	Expect(got.String() == rt.body).To(BeTrue())
	Expect(rt.executions).To(Equal(1))
	Expect(rt.opens).To(Equal(1))
}, Entry("immediate", gateway.WriteAuto), Entry("confirmed in chat", gateway.WritePropose))

var _ = It("routes an unbound browser approval to the proposing chat once across lost ack and replay", func() {
	ctx := context.Background()
	chats, err := chatstore.NewJSON(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	b := hostops.Binding{Principal: "owner", ChatID: "source-chat"}
	Expect(chats.CreateChat(ctx, studiosession.ChatRecord{Principal: b.Principal, ID: b.ChatID})).To(Succeed())
	rt := &captureReply{fixtureRuntime: newFixtureRuntime(), body: "private browser result"}
	lost := true
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: reportCaps()}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.DeliverOutput = func(ctx context.Context, a contract.Actor, chat hostops.Binding, op, addon, tool, resource string, payload json.RawMessage) error {
			Expect(chat).To(Equal(b))
			err := chats.AppendOutputOnce(ctx, a.UserID, chat.ChatID, op, addontools.HeldOutputResult(ctx, addon, tool, op, resource, payload))
			if lost {
				lost = false
				Expect(err).NotTo(HaveOccurred())
				return io.ErrUnexpectedEOF
			}
			return err
		}
	})
	DeferCleanup(f.close)
	p, e := f.broker.Propose(hostops.WithBinding(ctx, b), named("owner"), contract.Request{AddonID: "reports", OperationID: "run-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"generate","command":"fixture","host":"owner@fixture"}`)})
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
type racingReportRuntime struct {
	*captureReply
	lookup    chan struct{}
	committed chan struct{}
}

func (r *racingReportRuntime) Receipt(ctx context.Context, id string) (contract.Receipt, error) {
	close(r.lookup)
	select {
	case <-r.committed:
		return contract.Receipt{State: contract.ReceiptCommitted, OperationID: id, Result: contract.Result{Payload: json.RawMessage(`{"rows":7}`)}}, nil
	case <-ctx.Done():
		return contract.Receipt{}, ctx.Err()
	}
}

var _ = It("keeps reconciliation out of the browser delivery handoff", func() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rt := &racingReportRuntime{captureReply: &captureReply{fixtureRuntime: newFixtureRuntime(), body: "full preview"}, lookup: make(chan struct{}), committed: make(chan struct{})}
	published, dispatch, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	deliveries := make(chan string, 2)
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: reportCaps()}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.DeliverOutput = func(_ context.Context, _ contract.Actor, _ hostops.Binding, _, _, _, _ string, payload json.RawMessage) error {
			deliveries <- string(payload)
			return nil
		}
	})
	DeferCleanup(f.close)
	p, err := f.broker.Propose(hostops.WithBinding(ctx, hostops.Binding{Principal: "owner", ChatID: "source-chat"}), named("owner"), contract.Request{AddonID: "reports", OperationID: "run-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"generate","command":"fixture","host":"owner@fixture"}`)})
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

var _ = It("rejects unsafe output names, excessive counts and missing handles without trusting payload paths", func() {
	rt := newFixtureRuntime()
	b := &Broker{}
	binding := hostops.Binding{Principal: "owner", ChatID: "report"}
	for _, outputs := range [][]contract.OutputDescription{{{Name: "../report.txt", Handle: "output", MediaType: "text/plain"}}, {{Name: "report.txt", Handle: "https://example.test/", MediaType: "text/plain"}}, {{Name: "report.txt", Handle: "missing", MediaType: "text/plain"}}, make([]contract.OutputDescription, contract.MaxChatOutputs+1)} {
		r := contract.Result{Status: json.RawMessage(`{"rows":7}`), Payload: json.RawMessage(`{"files":[{"name":"report.txt","path":"/workspace/output/forged"}]}`), Outputs: outputs}
		b.opts.SaveOutput = func(context.Context, contract.Actor, hostops.Binding, contract.OutputDescription, io.Reader) (string, error) {
			Fail("unexpected file publication")
			return "", nil
		}
		b.publishOutputs(context.Background(), rt, binding, contract.Envelope{}, &r)
		Expect(r.Outputs).To(BeEmpty())
		var doc gateway.ChatOutputResult
		Expect(json.Unmarshal(r.Payload, &doc)).To(Succeed())
		Expect(string(doc.Status)).To(MatchJSON(`{"rows":7}`))
		if len(outputs) > contract.MaxChatOutputs {
			Expect(doc.PublicationError).NotTo(BeEmpty())
			continue
		}
		Expect(doc.Files).To(HaveLen(1))
		Expect(doc.Files[0].State).To(Equal("unavailable"))
		Expect(doc.Files[0].Path).To(BeEmpty())
		Expect(doc.Files[0].SavedBytes).To(BeZero())
	}
})

// A plain write (no chat outputs) that the chat left waiting and the person
// confirms in the browser is noted in the chat that made the call, once, as an
// applied change with the operation ID of the held one: the card draws the
// operation as applied, and the next turn tells the model. Before, the card kept
// saying it waits. The note is best effort: when it fails, the write stays made.
func plainWriteCaps() contract.Capabilities {
	c := reportCaps()
	c.ToolDefinitions[0].ChatOutputs = false
	c.ToolDefinitions[0].Name, c.Tools = "update", []string{"update"}
	return c
}

var _ = DescribeTable("notes a held plain write confirmed in the browser in the chat that made it", func(noteFails bool) {
	ctx := context.Background()
	chats, err := chatstore.NewJSON(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	b := hostops.Binding{Principal: "owner", ChatID: "source-chat"}
	Expect(chats.CreateChat(ctx, studiosession.ChatRecord{Principal: b.Principal, ID: b.ChatID})).To(Succeed())
	rt := &captureReply{fixtureRuntime: newFixtureRuntime()}
	notes, delivered := 0, 0
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: plainWriteCaps()}
		o.Credentials = &bindingSource{mode: gateway.WritePropose, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.DeliverOutput = func(context.Context, contract.Actor, hostops.Binding, string, string, string, string, json.RawMessage) error {
			delivered++
			return nil
		}
		o.NoteApplied = func(ctx context.Context, a contract.Actor, chat hostops.Binding, op, addon, tool, resource string, payload json.RawMessage) error {
			notes++
			Expect(chat).To(Equal(b))
			Expect(tool).To(Equal("update"))
			if noteFails {
				return io.ErrUnexpectedEOF
			}
			return chats.AppendOutputOnce(ctx, a.UserID, chat.ChatID, op, addontools.ToolName(addon, tool)+": confirmed\n"+addontools.AppliedOutputResult(ctx, addon, tool, op, resource, payload))
		}
	})
	DeferCleanup(f.close)
	p, e := f.broker.Propose(hostops.WithBinding(ctx, b), named("owner"), contract.Request{AddonID: "reports", OperationID: "held-write", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"update","command":"fixture","host":"owner@fixture"}`)})
	Expect(e).NotTo(HaveOccurred())
	person := named("owner")
	person.CredentialID = "session:owner"
	for range 2 {
		view, err := f.broker.Gateway().Confirm(ctx, person, p.ID, p.Digest)
		Expect(err).NotTo(HaveOccurred(), "a note in the chat decided the confirmation")
		Expect(view.State).To(Equal(gateway.ProposalApplied))
	}
	Expect(rt.executions).To(Equal(1))
	Expect(delivered).To(Equal(0), "a plain write went through the output delivery")
	Expect(notes).To(Equal(1), "the note is written once, by the confirmation that applied the write")
	entries, err := chats.Entries(ctx, b.ChatID, 0, 10)
	Expect(err).NotTo(HaveOccurred())
	if noteFails {
		Expect(entries).To(BeEmpty())
		return
	}
	Expect(entries).To(HaveLen(1))
	_, doc, _ := strings.Cut(entries[0].Text, "\n")
	var got struct {
		Kind    string `json:"kind"`
		Applied struct {
			ID string `json:"id"`
		} `json:"applied"`
		Note string `json:"note"`
	}
	Expect(json.Unmarshal([]byte(doc), &got)).To(Succeed())
	Expect(got.Kind).To(Equal("applied"))
	Expect(got.Applied.ID).To(Equal(p.ID), "the note does not name the held operation, so the card cannot draw it as applied")
	Expect(got.Note).To(HavePrefix(addontools.ConfirmedNote))
}, Entry("noted", false), Entry("the note fails and the write stays made", true))

var _ = It("does not note a held plain write in a chat when a chat turn confirms it", func() {
	ctx := context.Background()
	b := hostops.Binding{Principal: "owner", ChatID: "source-chat"}
	rt := &captureReply{fixtureRuntime: newFixtureRuntime()}
	notes := 0
	f := openBrokerFixture(ModeNamedUser, GinkgoT().TempDir(), rt.fixtureRuntime, &fixtureInstances{gen: 1, rt: rt}, &clock{t: time.Now()}, &account{blocked: map[string]bool{}}, func(o *BrokerOptions) {
		o.Tools = manifestTools{caps: plainWriteCaps()}
		o.Credentials = &bindingSource{mode: gateway.WriteAuto, repos: []string{"owner@fixture"}, token: "owner:fixture"}
		o.NoteApplied = func(context.Context, contract.Actor, hostops.Binding, string, string, string, string, json.RawMessage) error {
			notes++
			return nil
		}
	})
	DeferCleanup(f.close)
	// A change made at once in the chat is the chat's own tool result; the
	// confirmation runs bound to that chat.
	bound := hostops.WithBinding(ctx, b)
	p, e := f.broker.Propose(bound, named("owner"), contract.Request{AddonID: "reports", OperationID: "at-once", Generation: 1, Action: "write", Arguments: json.RawMessage(`{"tool":"update","command":"fixture","host":"owner@fixture"}`)})
	Expect(e).NotTo(HaveOccurred())
	person := named("owner")
	person.CredentialID = "session:owner"
	_, err := f.broker.Gateway().Confirm(bound, person, p.ID, p.Digest)
	Expect(err).NotTo(HaveOccurred())
	Expect(rt.executions).To(Equal(1))
	Expect(notes).To(Equal(0), "a confirmation bound to the chat was noted a second time")
})
