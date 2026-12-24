// SPDX-License-Identifier: MIT
package hostops

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type delegatedFixture struct {
	b        *Broker
	inflight *InFlight
	store    *delegations.FileStore
	host     *DelegatedHost
	handlers map[string]http.Handler
	bindings map[string]NotifyBinding
	denied   map[string]bool
	mu       sync.Mutex
	posts    []NotifyPost
	failed   []NotifyPost
	bodies   [][]byte
	// outcomes is what Post says of the files of a message; nil says nothing,
	// as an older frontend does.
	outcomes func(NotifyPost) []contract.MessageFileResult
}

func newDelegatedFixture() *delegatedFixture {
	f := &delegatedFixture{inflight: NewInFlight(), handlers: map[string]http.Handler{}, denied: map[string]bool{},
		bindings: map[string]NotifyBinding{
			"b-ann":   {ID: "b-ann", Owner: "ann", Kind: "telegram", Name: "Ann's bot", NotifyChat: "100", Enabled: true, Buttons: true},
			"b-bob":   {ID: "b-bob", Owner: "bob", Kind: "slack", Name: "Bob's bot", NotifyChat: "C1", Enabled: true},
			"b-off":   {ID: "b-off", Owner: "ann", Kind: "telegram", Name: "Off", NotifyChat: "100"},
			"b-quiet": {ID: "b-quiet", Owner: "ann", Kind: "telegram", Name: "No chat", Enabled: true},
			"b-sms":   {ID: "b-sms", Owner: "ann", Kind: "sms", Name: "Phone", NotifyChat: "+1", Enabled: true},
			"b-down":  {ID: "b-down", Owner: "ann", Kind: "sms", Name: "Down", NotifyChat: "+2", Enabled: true},
		}}
	var err error
	f.store, err = delegations.NewFileStore("")
	Expect(err).NotTo(HaveOccurred())
	f.b = New(f.inflight, always, contract.DefaultLimits())
	f.host = &DelegatedHost{
		Store:     f.store,
		Principal: func(a contract.Actor) string { return a.UserID },
		Allowed:   func(_ context.Context, owner, _ string) bool { return !f.denied[owner] },
		Binding: func(_ context.Context, id string) (NotifyBinding, error) {
			b, ok := f.bindings[id]
			if !ok {
				return NotifyBinding{}, ErrNotFound
			}
			return b, nil
		},
		Post: func(_ context.Context, p NotifyPost) (bool, []contract.MessageFileResult, error) {
			if p.Binding.ID == "b-down" {
				f.mu.Lock()
				f.failed = append(f.failed, p)
				f.mu.Unlock()
				return false, nil, Refusal("the chosen connection is turned off")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			f.posts = append(f.posts, p)
			var files []contract.MessageFileResult
			if f.outcomes != nil {
				files = f.outcomes(p)
			}
			return false, files, nil
		},
		Chat: func(_ context.Context, owner string, body []byte) ([]byte, error) {
			f.mu.Lock()
			f.bodies = append(f.bodies, body)
			f.mu.Unlock()
			if st, ok := strings.CutPrefix(owner, "status-"); ok {
				if st == "loading" {
					return nil, ChatRefusal(503, "", true)
				}
				code, _ := strconv.Atoi(st)
				return nil, ChatRefusal(code, "the route words\n/internal/path", false)
			}
			return []byte(`{"model":"m1","choices":[{"message":{"role":"assistant","content":"{\"ok\":true}","tool_calls":[{"id":"t1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`), nil
		},
	}
	Expect(RegisterDelegated(f.b, f.host)).To(Succeed())
	auth := NewStaticAuthority(map[string][]string{"notes": {"connector.notify", "connector.actions", "delegation.", "model.", "agent.", "tool.", "conversation.", "inbox."}, "other": {"connector.", "model.", "delegation.", "agent.", "tool.", "conversation.", "inbox."}, "nogrant": {"events."}})
	for _, id := range []string{"notes", "other", "nogrant"} {
		f.handlers[id] = f.b.HandlerForRuntime(id, "secret-"+id, auth, 0, "")
	}
	return f
}

func (f *delegatedFixture) call(addon, operationID, op string, args any) (int, contract.HostResponse) {
	raw, _ := json.Marshal(args)
	b, _ := json.Marshal(contract.HostRequest{OperationID: operationID, Op: op, Arguments: raw})
	req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(b))
	req.Header.Set(contract.HostCredentialHeader, "secret-"+addon)
	rec := httptest.NewRecorder()
	f.handlers[addon].ServeHTTP(rec, req)
	var out contract.HostResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (f *delegatedFixture) live(addon, op, user string) {
	e := env(addon, op, "read", time.Now().Add(time.Minute))
	e.Authority.Actor.UserID = user
	DeferCleanup(f.inflight.Begin(e))
}

func (f *delegatedFixture) delegate(user, addon, binding, model string) string {
	d, err := f.store.Put(context.Background(), user, addon, binding, model, time.Now())
	Expect(err).NotTo(HaveOccurred())
	return d.ID
}

func refusedWith(code int, out contract.HostResponse, status int, errCode string) {
	ExpectWithOffset(1, code).To(Equal(status), "%+v", out)
	ExpectWithOffset(1, out.Error).NotTo(BeNil())
	ExpectWithOffset(1, out.Error.Code).To(Equal(errCode))
}

var _ = Describe("Delegated host operations", func() {
	var f *delegatedFixture
	BeforeEach(func() { f = newDelegatedFixture() })

	It("registers only without a feature, an admin check or an idempotent cache", func() {
		b := New(NewInFlight(), always, contract.DefaultLimits())
		h := func(context.Context, Call) (json.RawMessage, error) { return nil, nil }
		Expect(b.Register(Spec{Op: "x.y", Scope: ScopeDelegated, Feature: "chats", Handler: h})).NotTo(Succeed())
		Expect(b.Register(Spec{Op: "x.z", Scope: ScopeDelegated, Idempotent: true, Handler: h})).NotTo(Succeed())
		Expect(b.Register(Spec{Op: "x.w", Scope: ScopeDelegated, Handler: h})).To(Succeed())
		_, _, risk, ok := DescribeOperation(contract.ConnectorNotifyOp)
		Expect(ok).To(BeTrue())
		Expect(risk).To(Equal(RiskNetwork))
		for _, op := range contract.DelegatedOps {
			Expect(SupportedOperations()).To(ContainElement(op))
			Expect(Privileged(op)).To(BeFalse(), op)
		}
	})

	Context("refusals", func() {
		It("refuses an add-on without the grant", func() {
			id := f.delegate("ann", "nogrant", "b-ann", "m1")
			code, out := f.call("nogrant", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostUnknownOp)
			code, out = f.call("nogrant", "bg1", contract.ModelChatOp, map[string]any{"delegation": id, "messages": []any{map[string]string{"role": "user", "content": "hi"}}})
			refusedWith(code, out, http.StatusForbidden, contract.HostUnknownOp)
			Expect(f.posts).To(BeEmpty())
		})

		It("refuses a background call that names no delegation", func() {
			code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"text": "hi"})
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		})

		It("refuses the delegation of another add-on and an unknown one", func() {
			theirs := f.delegate("ann", "other", "b-ann", "m1")
			code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": theirs, "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			code, out = f.call("notes", "bg1", contract.ModelChatOp, map[string]any{"delegation": theirs, "messages": []any{map[string]string{"role": "user", "content": "hi"}}})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			code, out = f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": "dlg_aaaaaaaaaaaaaaaaaaaa", "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			Expect(f.posts).To(BeEmpty())
		})

		It("refuses, in a live request, the delegation of another person", func() {
			bobs := f.delegate("bob", "notes", "b-bob", "m1")
			f.delegate("ann", "notes", "b-ann", "m1")
			f.live("notes", "op-ann", "ann")
			code, out := f.call("notes", "op-ann", contract.ConnectorNotifyOp, map[string]any{"delegation": bobs, "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			Expect(f.posts).To(BeEmpty())
		})

		It("refuses arguments that name a person or an add-on", func() {
			id := f.delegate("ann", "notes", "b-ann", "m1")
			for _, name := range []string{"owner", "userId", "addon", "binding"} {
				code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi", name: "bob"})
				refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			}
		})

		It("refuses a binding that belongs to another owner, or is gone", func() {
			id := f.delegate("ann", "notes", "b-bob", "m1")
			code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			id = f.delegate("ann", "other", "b-gone", "m1")
			code, out = f.call("other", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
		})

		It("refuses an owner who lost the feature or the account", func() {
			id := f.delegate("ann", "notes", "b-ann", "m1")
			f.denied["ann"] = true
			code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
		})

		It("says when the binding is off, has no chat, or none was chosen", func() {
			for _, b := range []string{"b-off", "b-quiet", ""} {
				id := f.delegate("ann", "notes", b, "m1")
				code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
				refusedWith(code, out, http.StatusConflict, contract.HostConflict)
				Expect(out.Error.Message).NotTo(Equal("conflict"))
				if b == "b-quiet" {
					Expect(out.Error.Message).To(ContainSubstring("Send my reminders and notices to"), "it says which setting to open")
				}
			}
		})

		It("refuses a model other than the chosen one, and a delegation with none", func() {
			id := f.delegate("ann", "notes", "", "m1")
			msgs := []any{map[string]string{"role": "user", "content": "hi"}}
			code, out := f.call("notes", "bg1", contract.ModelChatOp, map[string]any{"delegation": id, "model": "bigger", "messages": msgs})
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			none := f.delegate("ann", "other", "b-ann", "")
			code, out = f.call("other", "bg1", contract.ModelChatOp, map[string]any{"delegation": none, "messages": msgs})
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(f.bodies).To(BeEmpty())
		})

		DescribeTable("maps each refusal of the chat route to what the add-on can act on",
			func(owner string, status int, code, words string) {
				id := f.delegate(owner, "notes", "", "m1")
				got, out := f.call("notes", "bg1", contract.ModelChatOp, map[string]any{"delegation": id, "messages": []any{map[string]string{"role": "user", "content": "hi"}}})
				refusedWith(got, out, status, code)
				Expect(out.Error.Message).To(ContainSubstring(words))
				Expect(out.Error.Message).NotTo(ContainSubstring("/internal/path"))
			},
			Entry("a request the model cannot take", "status-400", http.StatusBadRequest, contract.HostBadRequest, "the route words"),
			Entry("an invalid request", "status-422", http.StatusBadRequest, contract.HostBadRequest, "the route words"),
			Entry("an account or model the person may not use", "status-403", http.StatusForbidden, contract.HostScope, "not allowed"),
			Entry("no account", "status-401", http.StatusForbidden, contract.HostScope, "not allowed"),
			Entry("a spent quota", "status-429", http.StatusConflict, contract.HostConflict, "quota"),
			Entry("an unknown model", "status-404", http.StatusConflict, contract.HostConflict, "the route words"),
			Entry("a model that is loading", "status-loading", http.StatusConflict, contract.HostConflict, "loading"),
			Entry("a server error, whose text stays in the log", "status-500", http.StatusConflict, contract.HostConflict, "the model failed to answer"),
		)

		It("refuses model.chat where no model runs", func() {
			f.host.ChatOff = "this add-on owner runs no models"
			id := f.delegate("ann", "notes", "", "m1")
			code, out := f.call("notes", "bg1", contract.ModelChatOp, map[string]any{"delegation": id, "messages": []any{map[string]string{"role": "user", "content": "hi"}}})
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(out.Error.Message).To(ContainSubstring("no models"))
		})

		It("limits the messages of one delegation in an hour", func() {
			id := f.delegate("ann", "notes", "b-ann", "")
			for i := 0; i < NotifyPerHour; i++ {
				code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
				Expect(code).To(Equal(http.StatusOK), "%+v", out)
			}
			code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		})
	})

	It("gives the person of a live request their own delegation, and nothing in the background", func() {
		id := f.delegate("ann", "notes", "b-ann", "m1")
		code, out := f.call("notes", "bg1", contract.DelegationGetOp, map[string]any{})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		f.live("notes", "op-ann", "ann")
		code, out = f.call("notes", "op-ann", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var v contract.DelegationView
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		Expect(v.Delegation).To(Equal(id))
		Expect(v.Model).To(Equal("m1"))
		Expect(v.Binding).To(Equal(&contract.DelegationBinding{Kind: "telegram", Name: "Ann's bot", Buttons: true}))

		f.live("notes", "op-bob", "bob")
		code, out = f.call("notes", "op-bob", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		Expect(v.Delegation).To(BeEmpty())
	})

	It("sends a message with actions, and delivers one answer once to that add-on only", func() {
		id := f.delegate("ann", "notes", "b-ann", "")
		code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Deploy?", "actions": []map[string]string{{"id": "yes", "label": "Deploy"}, {"id": "no", "label": "Wait"}}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var res contract.NotifyResult
		Expect(json.Unmarshal(out.Result, &res)).To(Succeed())
		Expect(res.Delegation).To(Equal(id))
		Expect(res.Buttons).To(BeTrue())
		Expect(f.posts).To(HaveLen(1))
		p := f.posts[0]
		Expect(p.Binding.ID).To(Equal("b-ann"))
		Expect(p.Actions).To(HaveLen(2))
		Expect(p.Actions[0].ID).To(HavePrefix(contract.DelegatedActionsPrefix))
		Expect(contract.ValidMessageActions(p.Actions)).To(Succeed())

		tok := strings.TrimPrefix(p.Actions[1].ID, contract.DelegatedActionsPrefix)
		won, err := f.store.Consume(context.Background(), tok, delegations.Sender{ID: "42", Name: "Ann", Owner: false}, "button", time.Now())
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())

		code, out = f.call("other", "bg2", contract.ConnectorActionsOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK))
		var got contract.ActionsResult
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Actions).To(BeEmpty())

		code, out = f.call("notes", "bg2", contract.ConnectorActionsOp, map[string]any{"waitSeconds": 1})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Actions).To(HaveLen(1))
		ev := got.Actions[0]
		Expect(ev.Notification).To(Equal(res.Notification))
		Expect(ev.Action).To(Equal("no"))
		Expect(ev.Delegation).To(Equal(id))
		Expect(ev.Binding).To(Equal(contract.DelegationBinding{ID: "b-ann", Kind: "telegram", Name: "Ann's bot"}))
		// false is said, not left out: an add-on tells it from an older host.
		Expect(ev.Sender).To(Equal(contract.ActionSender{ID: "42", Name: "Ann", Owner: new(bool)}))
		Expect(ev.Via).To(Equal("button"))

		// Not acknowledged: the next read returns it again, so an answer whose
		// reply was lost on the way to the add-on is not lost.
		code, out = f.call("notes", "bg3", contract.ConnectorActionsOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Actions).To(HaveLen(1))
		// Another add-on cannot acknowledge it.
		code, _ = f.call("other", "bg4", contract.ConnectorActionsOp, map[string]any{"ack": []string{res.Notification}})
		Expect(code).To(Equal(http.StatusOK))
		code, out = f.call("notes", "bg5", contract.ConnectorActionsOp, map[string]any{"ack": []string{res.Notification}})
		Expect(code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(out.Result, &got)).To(Succeed())
		Expect(got.Actions).To(BeEmpty(), "acknowledged")
		code, out = f.call("notes", "bg6", contract.ConnectorActionsOp, map[string]any{"ack": []string{"../x"}})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
	})

	It("gives a message on a kind without buttons a reply code, and none with buttons", func() {
		id := f.delegate("ann", "notes", "b-sms", "")
		code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Deploy?", "actions": []map[string]string{{"id": "yes", "label": "Deploy"}}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts).To(HaveLen(1))
		c := f.posts[0].Code
		Expect(c).To(MatchRegexp(`^[A-Z2-9]{4}$`))
		_, ok, _ := f.store.LatestByWord(context.Background(), "b-sms", "+1", "deploy", time.Now())
		Expect(ok).To(BeFalse(), "the label alone is not an answer")
		_, ok, _ = f.store.LatestByWord(context.Background(), "b-sms", "+1", contract.ReplyWord("Deploy "+c), time.Now())
		Expect(ok).To(BeTrue())

		id = f.delegate("ann", "other", "b-ann", "")
		code, _ = f.call("other", "bg2", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Deploy?", "actions": []map[string]string{{"id": "yes", "label": "Deploy"}}})
		Expect(code).To(Equal(http.StatusOK))
		Expect(f.posts[1].Code).To(BeEmpty(), "a kind with buttons takes taps only")
		tok := strings.TrimPrefix(f.posts[1].Actions[0].ID, contract.DelegatedActionsPrefix)
		a, ok, _ := f.store.ActionByToken(context.Background(), tok)
		Expect(ok).To(BeTrue())
		Expect(a.Word).To(BeEmpty())
	})

	It("removes the actions of a message the connection did not take", func() {
		id := f.delegate("ann", "notes", "b-down", "")
		code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Deploy?", "actions": []map[string]string{{"id": "yes", "label": "Deploy"}}})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		ids, err := f.store.Addons(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(ConsistOf("notes"), "the delegation stays")
		Expect(f.failed).To(HaveLen(1))
		p := f.failed[0]
		_, ok, _ := f.store.LatestByWord(context.Background(), "b-down", "+2", contract.ReplyWord("Deploy "+p.Code), time.Now())
		Expect(ok).To(BeFalse(), "the reply word of the message nobody got")
		_, ok, _ = f.store.ActionByToken(context.Background(), strings.TrimPrefix(p.Actions[0].ID, contract.DelegatedActionsPrefix))
		Expect(ok).To(BeFalse(), "the action of the message nobody got")
		Expect(f.store.Pending(context.Background(), "notes", 10)).To(BeEmpty())
	})

	It("runs the chosen model as the owner, with tools and structured output", func() {
		id := f.delegate("ann", "notes", "", "m1")
		args := map[string]any{"delegation": id, "messages": []any{map[string]string{"role": "user", "content": "hi"}},
			"tools":           []any{map[string]any{"type": "function", "function": map[string]any{"name": "lookup", "parameters": map[string]any{"type": "object"}}}},
			"response_format": map[string]any{"type": "json_object"}, "max_tokens": 64, "temperature": 0.2}
		code, out := f.call("notes", "bg1", contract.ModelChatOp, args)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var res contract.ChatResult
		Expect(json.Unmarshal(out.Result, &res)).To(Succeed())
		Expect(res.Model).To(Equal("m1"))
		Expect(res.FinishReason).To(Equal("tool_calls"))
		Expect(string(res.Message)).To(ContainSubstring(`"lookup"`))
		Expect(string(res.Usage)).To(ContainSubstring(`"total_tokens":5`))
		Expect(f.bodies).To(HaveLen(1))
		var sent map[string]any
		Expect(json.Unmarshal(f.bodies[0], &sent)).To(Succeed())
		Expect(sent["model"]).To(Equal("m1"))
		Expect(sent["stream"]).To(Equal(false))
		Expect(sent).To(HaveKey("tools"))
		Expect(sent).To(HaveKey("response_format"))

		// The same with the person present: the ID may be left out.
		f.live("notes", "op-ann", "ann")
		code, out = f.call("notes", "op-ann", contract.ModelChatOp, map[string]any{"messages": []any{map[string]string{"role": "user", "content": "hi"}}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
	})

	It("bounds the background calls of one add-on", func() {
		id := f.delegate("ann", "notes", "", "m1")
		release := make(chan struct{})
		started := make(chan struct{}, 8)
		f.host.Chat = func(context.Context, string, []byte) ([]byte, error) {
			started <- struct{}{}
			<-release
			return []byte(`{"choices":[{"message":{"role":"assistant","content":"x"},"finish_reason":"stop"}]}`), nil
		}
		args := map[string]any{"delegation": id, "messages": []any{map[string]string{"role": "user", "content": "hi"}}}
		var wg sync.WaitGroup
		for i := 0; i < backgroundRunning; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); f.call("notes", "bg", contract.ModelChatOp, args) }()
		}
		for i := 0; i < backgroundRunning; i++ {
			Eventually(started).Should(Receive())
		}
		code, out := f.call("notes", "bg", contract.ModelChatOp, args)
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		close(release)
		wg.Wait()
	})
})

var _ = Describe("an add-on that only reports things to remind", func() {
	It("still refuses connector.notify for that add-on", func() {
		f := newDelegatedFixture()
		// The person allowed the inbox and a connection for its reminders.
		id := f.delegate("ann", "nogrant", "b-ann", "")
		_, err := f.store.SetAgents(context.Background(), "ann", "nogrant", nil, time.Now(), delegations.AllowInbox())
		Expect(err).NotTo(HaveOccurred())
		f.live("nogrant", "bg1", "ann")
		code, out := f.call("nogrant", "bg1", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"})
		refusedWith(code, out, http.StatusForbidden, contract.HostUnknownOp)
		Expect(f.posts).To(BeEmpty())
	})
})

var _ = Describe("consent given for reminders only, then the add-on asks to send", func() {
	It("is not used by any delegated operation and is not shown to the add-on", func() {
		f := newDelegatedFixture()
		ctx := context.Background()
		_, err := f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(),
			delegations.RemindInbox(), delegations.RemindThrough([]delegations.Connection{{Binding: "b-ann"}}))
		Expect(err).NotTo(HaveOccurred())
		// A later change of the record keeps it that way.
		d, err := f.store.Put(ctx, "ann", "notes", "", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ForReminders().InboxAllowed()).To(BeTrue())
		Expect(d.ForReminders().Connections()).To(Equal([]delegations.Connection{{Binding: "b-ann"}}))
		f.live("notes", "bg1", "ann")

		code, out := f.call("notes", "bg1", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var view contract.DelegationView
		Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
		Expect(view.Binding).To(BeNil())
		Expect(view.Connections).To(BeEmpty())
		Expect(*view.Inbox).To(BeFalse())

		code, out = f.call("notes", "bg2", contract.ConnectorNotifyOp, map[string]any{"delegation": d.ID, "text": "hi"})
		Expect(code).NotTo(Equal(http.StatusOK), "%+v", out)
		code, out = f.call("notes", "bg3", contract.InboxPostOp, map[string]any{"delegation": d.ID, "title": "hi"})
		Expect(code).NotTo(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts).To(BeEmpty())
	})
})
