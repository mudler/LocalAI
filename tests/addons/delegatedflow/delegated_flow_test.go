//go:build linux && auth

// SPDX-License-Identifier: MIT

// Package delegatedflow runs the delegated host operations end to end with a
// real add-on process (the reference add-on hostops-example): the person
// makes a delegation, the add-on learns its ID in a live request, then with
// no request in progress it sends the person a message with two actions,
// reads the answer and runs the person's model with a tool and a JSON
// schema. It also runs the person's saved agent (agent.run), follows the run
// (agent.result) and has the reply sent to the person's connection.
//
// What is real: the runtime supervisor and client, the add-on executable, the
// host operation broker and its loopback channel, the delegated operations and
// their store in the account database. What is not: the connector platform
// (a recorder stands in for the outbox of the binding; the routing of a tap
// has its own tests in core/services/studio), the model (a fake chat
// route that checks the request) and the agent runs (a fake runner; the runs
// themselves and the tools they may call have their own tests in
// core/services/studio).
//
// own_tools_test.go does run a real agent run, in the whole application, to
// show that it calls the add-on's own tools.
package delegatedflow_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDelegatedFlow(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Delegated host operations end to end")
}

const addonID = "hostops-example"

var binary string

var _ = BeforeSuite(func() {
	binary = filepath.Join(GinkgoT().TempDir(), addonID)
	cmd := exec.Command("go", "build", "-o", binary, "./addons/internal/hostopsdemo/cmd/hostops-example")
	cmd.Dir = "../../.."
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(out))
})

// revocable is the grant of the add-on, which the administrator can take back
// while it runs.
type revocable struct {
	hostops.Authority
	revoked atomic.Bool
}

func (r *revocable) Allows(addon, op string) (bool, hostops.Reason) {
	if r.revoked.Load() && (strings.HasPrefix(op, "model.") || strings.HasPrefix(op, "agent.")) {
		return false, hostops.ReasonNotGranted
	}
	return r.Authority.Allows(addon, op)
}

// outbox records the messages that the binding would send.
type outbox struct {
	mu   sync.Mutex
	sent []hostops.NotifyPost
}

func (o *outbox) post(_ context.Context, p hostops.NotifyPost) (bool, []contract.MessageFileResult, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, p)
	return false, nil, nil
}

func (o *outbox) all() []hostops.NotifyPost {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.sent)
}

// runner stands for the host's unattended runs of saved agents: a run of
// "ag1" ends after a short time with a reply.
type runner struct {
	mu      sync.Mutex
	gone    atomic.Bool
	starts  []hostops.AgentRunStart
	owners  []string
	started map[string]time.Time
}

func (r *runner) Start(_ context.Context, owner string, in hostops.AgentRunStart) (string, error) {
	if r.gone.Load() || in.AgentID != "ag1" {
		return "", hostops.ErrAgentGone
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts = append(r.starts, in)
	r.owners = append(r.owners, owner)
	id := "run" + string(rune('a'+len(r.starts)))
	r.started[id+"|"+in.Delegation] = time.Now()
	return id, nil
}

func (r *runner) State(_ context.Context, _, delegation, run string) (hostops.AgentRunState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at, ok := r.started[run+"|"+delegation]
	if !ok {
		return hostops.AgentRunState{}, hostops.ErrRunNotFound
	}
	if time.Since(at) < 1500*time.Millisecond {
		return hostops.AgentRunState{Running: true}, nil
	}
	return hostops.AgentRunState{Status: contract.AgentRunDone, Reply: "3 orders and 1 refund."}, nil
}

func (r *runner) Going(_ context.Context, _, delegation string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for k, at := range r.started {
		if strings.HasSuffix(k, "|"+delegation) && time.Since(at) < 1500*time.Millisecond {
			n++
		}
	}
	return n, nil
}

func (r *runner) Tools(context.Context, string, string, string) ([]contract.DelegationTool, error) {
	return []contract.DelegationTool{{Name: "web_search", Source: "host", ReadOnly: true}}, nil
}

func (r *runner) AgentName(_ context.Context, _, agentID string) (string, bool, error) {
	if r.gone.Load() || agentID != "ag1" {
		return "", false, nil
	}
	return "Researcher", true, nil
}

// chatsFake stands for the host's chats: one web conversation of alice, in
// which posted messages are kept.
type chatsFake struct {
	mu     sync.Mutex
	posted []hostops.ConversationMessage
}

func (c *chatsFake) Place(_ context.Context, owner, chatID string) (hostops.ConversationPlace, error) {
	if owner != "alice" || chatID != "chat-1" {
		return hostops.ConversationPlace{}, hostops.ErrNotFound
	}
	return hostops.ConversationPlace{ChatID: chatID}, nil
}

func (c *chatsFake) Post(_ context.Context, _ string, in hostops.ConversationMessage) (bool, []contract.MessageFileResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.posted = append(c.posted, in)
	return false, nil, nil
}

func (c *chatsFake) all() []hostops.ConversationMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.posted)
}

type status struct {
	Conversation *contract.ConversationView       `json:"conversation"`
	Posted       *contract.ConversationPostResult `json:"posted"`
	Delegation   string                           `json:"delegation"`
	Binding      *contract.DelegationBinding      `json:"binding"`
	Model        string                           `json:"model"`
	Notification string                           `json:"notification"`
	Buttons      bool                             `json:"buttons"`
	Answer       *contract.ActionEvent            `json:"answer"`
	Chat         *contract.ChatResult             `json:"chat"`
	Agent        *contract.DelegationAgent        `json:"agent"`
	Run          *contract.AgentRunResult         `json:"run"`
	Refusals     []string                         `json:"refusals"`
	Done         bool                             `json:"done"`
	Marked       []string                         `json:"marked"`
	Agents       []contract.DelegationAgentRef    `json:"agents"`
}

var _ = Describe("an add-on acting for a person with no request in progress", func() {
	const alice, bob = "alice", "bob"
	var (
		store    delegations.Store
		inst     addonruntime.Instance
		box      *outbox
		grant    *revocable
		agents   *runner
		chats    atomic.Int32
		chatBody atomic.Value
		opSeq    int
		convs    *chatsFake
		inbox    *notify.Service
		// inChat is the chat the next call of the person is made from.
		inChat string
		// owners is who owns which binding.
		owners = map[string]string{"b-alice": alice, "b-bob": bob}
	)

	call := func(tool, user string, args map[string]any) (json.RawMessage, error) {
		opSeq++
		if args == nil {
			args = map[string]any{}
		}
		args["tool"] = tool
		raw, _ := json.Marshal(args)
		e := contract.Envelope{
			Request:   contract.Request{AddonID: addonID, OperationID: "live" + strings.Repeat("0", 8) + string(rune('a'+opSeq%26)) + string(rune('a'+opSeq/26)), Generation: 1, Action: "read", Arguments: raw},
			Authority: contract.Authority{Actor: contract.Actor{UserID: user, CredentialID: "chats", Mode: "named-user"}, Scope: "read", ExpiresAt: time.Now().Add(time.Minute)},
		}
		ctx := context.Background()
		if inChat != "" {
			ctx = hostops.WithBinding(ctx, hostops.Binding{Principal: user, ChatID: inChat})
		}
		res, err := inst.Client.Read(ctx, e)
		return res.Payload, err
	}
	statusOf := func() status {
		raw, err := call("status", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		var s status
		Expect(json.Unmarshal(raw, &s)).To(Succeed())
		return s
	}
	waitDone := func() status {
		var s status
		Eventually(func() bool { s = statusOf(); return s.Done }, 40*time.Second, 100*time.Millisecond).Should(BeTrue())
		return s
	}

	BeforeEach(func() {
		if goruntime.GOOS != "linux" {
			Skip("the reference add-on is built for Linux")
		}
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		store, err = delegations.NewGormStore(db)
		Expect(err).NotTo(HaveOccurred())
		rows, err := notify.NewGORM(db)
		Expect(err).NotTo(HaveOccurred())
		inbox = notify.NewService(notify.Options{Store: rows})
		box = &outbox{}
		agents = &runner{started: map[string]time.Time{}}
		chats.Store(0)
		convs, inChat = &chatsFake{}, ""

		limits := contract.DefaultLimits()
		limits.ReadTimeout = 10 * time.Second
		in := hostops.NewInFlight()
		broker := hostops.New(in, func(string, string) bool { return true }, limits)
		Expect(hostops.RegisterDelegated(broker, &hostops.DelegatedHost{
			Store:     store,
			Principal: func(a contract.Actor) string { return a.UserID },
			Inbox:     inbox,
			MayUse:    func(context.Context, string, string) error { return nil },
			// What the host reads from the installed manifest: its title, and
			// the purposes and roles it declares.
			Addon: func(context.Context, string) (hostops.AddonFacts, bool, error) {
				return hostops.AddonFacts{Name: "Reference", Purposes: []string{"questions", "results"}, Roles: []string{"worker", "checker"}}, true, nil
			},
			Allowed: func(_ context.Context, owner, _ string) bool { return owner == alice || owner == bob },
			Binding: func(_ context.Context, id string) (hostops.NotifyBinding, error) {
				o, ok := owners[id]
				if !ok {
					return hostops.NotifyBinding{}, hostops.ErrNotFound
				}
				// The binding of alice has no buttons: the person answers with a word.
				return hostops.NotifyBinding{ID: id, Owner: o, Kind: "chatapp", Name: "Phone", NotifyChat: "42", Enabled: true}, nil
			},
			Post: box.post,
			Chat: func(_ context.Context, owner string, body []byte) ([]byte, error) {
				chats.Add(1)
				chatBody.Store(string(body))
				if owner != alice {
					return nil, hostops.ChatRefusal(403, "not this owner", false)
				}
				return []byte(`{"model":"m1","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"record_decision","arguments":"{\"decision\":\"publish\"}"}}]}}],"usage":{"prompt_tokens":40,"completion_tokens":9,"total_tokens":49}}`), nil
			},
			Agents:        agents,
			Conversations: convs,
			CallTool: func(_ context.Context, owner string, in hostops.ToolCall) (hostops.ToolOutcome, error) {
				return hostops.ToolOutcome{OK: true, Output: owner + " read with " + in.Tool}, nil
			},
		})).To(Succeed())
		grant = &revocable{Authority: hostops.NewStaticAuthority(map[string][]string{addonID: {"delegation.", "connector.", "model.", "agent.", "conversation.", "tool.", "inbox."}})}
		sup, err := addonruntime.NewSupervisor(addonruntime.Config{
			StateRoot: GinkgoT().TempDir(), DataRoot: GinkgoT().TempDir(), Limits: limits, ReadyTimeout: 10 * time.Second, StableHealth: time.Second,
			HostOps: &addonruntime.HostOps{Broker: broker, InFlight: in, Authority: grant},
		})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(sup.Close(context.Background())).To(Succeed()) })

		raw, err := os.ReadFile("../../../addons/internal/hostopsdemo/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(raw)
		Expect(err).NotTo(HaveOccurred())
		m.OS, m.Arch = goruntime.GOOS, goruntime.GOARCH
		dir := GinkgoT().TempDir()
		exe, err := os.ReadFile(binary)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, addonID), exe, 0o500)).To(Succeed())
		receipt := packages.PackageReceipt{Manifest: m, Directory: dir, Digest: "sha256:example"}
		rb, _ := json.Marshal(receipt)
		Expect(os.WriteFile(filepath.Join(dir, "receipt.json"), rb, 0o400)).To(Succeed())
		inst, err = sup.Start(context.Background(), receipt, 1)
		Expect(err).NotTo(HaveOccurred())
	})

	// answer stands for the person who answers in the messaging app: the
	// inbound path consumes the action as the connector manager does.
	answer := func(label string) {
		var tok string
		Eventually(func() string {
			sent := box.all()
			if len(sent) == 0 {
				return ""
			}
			for _, a := range sent[len(sent)-1].Actions {
				if strings.EqualFold(a.Label, label) {
					tok = strings.TrimPrefix(a.ID, contract.DelegatedActionsPrefix)
				}
			}
			return tok
		}, 10*time.Second, 50*time.Millisecond).ShouldNot(BeEmpty())
		a, ok, err := store.ActionByToken(context.Background(), tok)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(a.Binding).To(Equal("b-alice"))
		won, err := store.Consume(context.Background(), tok, delegations.Sender{ID: "42", Name: "Alice"}, "reply", time.Now())
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())
	}

	It("writes back into the conversation it was used in, and reads with a ticked tool", func() {
		ctx := context.Background()
		d, err := store.SetAgents(ctx, alice, addonID, []delegations.DelegatedAgent{{Agent: "ag1", Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "h"}}}}, time.Now(),
			delegations.ShowToolNames(), delegations.AllowToolCalls(), delegations.AllowConversations())
		Expect(err).NotTo(HaveOccurred())

		inChat = "chat-1"
		_, err = call("watch", alice, map[string]any{"order": "A-2"})
		Expect(err).NotTo(HaveOccurred())
		inChat = ""
		Eventually(convs.all, 15*time.Second, 100*time.Millisecond).Should(HaveLen(1))
		got := convs.all()[0]
		Expect(got.Place.ChatID).To(Equal("chat-1"))
		Expect(got.Text).To(Equal("Order A-2 has shipped."))
		Expect(got.Actions).To(HaveLen(1))
		s := statusOf()
		Expect(s.Refusals).To(BeEmpty())
		Expect(s.Conversation.Delegation).To(Equal(d.ID))
		Expect(s.Conversation.Conversation).To(HavePrefix("cnv_"))
		Expect(s.Conversation.Conversation).NotTo(ContainSubstring("chat-1"))

		raw, err := call("peek", alice, map[string]any{"name": "web_search", "arguments": map[string]any{"query": "x"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring("alice read with web_search"))
	})

	It("keeps a notification in the person's inbox, and none once they stop", func() {
		ctx := context.Background()
		_, err := store.SetAgents(ctx, alice, addonID, nil, time.Now(), delegations.AllowInbox())
		Expect(err).NotTo(HaveOccurred())
		raw, err := call("tell", alice, map[string]any{"order": "A-2"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(contract.InboxCreated))
		raw, err = call("tell", alice, map[string]any{"order": "A-2", "failed": true})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(contract.InboxRenewed))
		list, err := inbox.List(ctx, alice, false, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Title).To(Equal("Order A-2 could not be shipped"))
		Expect(list[0].Params).To(HaveKeyWithValue("name", "Reference"))

		Expect(store.Delete(ctx, alice, addonID)).To(Succeed())
		raw, err = call("tell", alice, map[string]any{"order": "A-3"})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(`"allowed":false`))
		Expect(inbox.List(ctx, alice, false, 0)).To(HaveLen(1))
	})

	It("gives no handle outside a chat, and none without the agreement", func() {
		ctx := context.Background()
		_, err := store.SetAgents(ctx, alice, addonID, nil, time.Now(), delegations.AllowConversations())
		Expect(err).NotTo(HaveOccurred())
		raw, err := call("watch", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(contract.ConversationUnattended))

		_, err = store.SetAgents(ctx, alice, addonID, nil, time.Now())
		Expect(err).NotTo(HaveOccurred())
		inChat = "chat-1"
		raw, err = call("watch", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(ContainSubstring(contract.ConversationNotAllowed))
		Expect(convs.all()).To(BeEmpty())
	})

	It("messages the person, reads and acknowledges the answer and runs the person's model", func() {
		d, err := store.Put(context.Background(), alice, addonID, "b-alice", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())

		// The live request: the add-on learns the ID, not the person.
		raw, err := call("link", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		var v contract.DelegationView
		Expect(json.Unmarshal(raw, &v)).To(Succeed())
		Expect(v.Delegation).To(Equal(d.ID))
		Expect(v.Model).To(Equal("m1"))
		Expect(v.Binding.Kind).To(Equal("chatapp"))
		Expect(string(raw)).NotTo(ContainSubstring(alice))

		_, err = call("start", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		answer("Publish")
		s := waitDone()
		Expect(s.Refusals).To(BeEmpty())

		sent := box.all()
		Expect(sent).To(HaveLen(1))
		Expect(sent[0].Binding.ID).To(Equal("b-alice"))
		Expect(sent[0].Text).To(Equal("The nightly report is ready. Publish it?"))
		Expect(sent[0].Actions).To(HaveLen(2))
		Expect(s.Buttons).To(BeFalse(), "the kind has no buttons: the host adds the words")

		Expect(s.Answer).NotTo(BeNil())
		Expect(s.Answer.Action).To(Equal("publish"))
		Expect(s.Answer.Via).To(Equal("reply"))
		Expect(s.Answer.Sender.ID).To(Equal("42"))
		Expect(s.Answer.Binding.Name).To(Equal("Phone"))
		// The add-on acknowledged the answer after its work: nothing is left
		// for a second read.
		left, err := store.Pending(context.Background(), addonID, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(left).To(BeEmpty())

		Expect(s.Chat).NotTo(BeNil())
		Expect(s.Chat.Model).To(Equal("m1"))
		Expect(s.Chat.FinishReason).To(Equal("tool_calls"))
		Expect(string(s.Chat.Message)).To(ContainSubstring("record_decision"))
		body := chatBody.Load().(string)
		Expect(body).To(ContainSubstring(`"model":"m1"`))
		Expect(body).To(ContainSubstring(`"json_schema"`))
		Expect(body).To(ContainSubstring(`"tools"`))
		Expect(body).To(ContainSubstring(`"stream":false`))
	})

	It("refuses an ID the add-on did not get from the person, or another person's", func() {
		_, err := store.Put(context.Background(), alice, addonID, "b-alice", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		other, err := store.Put(context.Background(), bob, "another-addon", "b-bob", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())

		for _, id := range []string{"dlg_aaaaaaaaaaaaaaaaaaaa", other.ID} {
			_, err = call("start", alice, map[string]any{"delegation": id})
			Expect(err).NotTo(HaveOccurred())
			s := waitDone()
			Expect(s.Refusals).To(Equal([]string{"connector.notify: " + contract.HostScope}), id)
		}
		// In a live request of bob, the add-on sees no delegation: bob made
		// none for it, and the one of alice is not his.
		raw, err := call("link", bob, nil)
		Expect(err).NotTo(HaveOccurred())
		var v contract.DelegationView
		Expect(json.Unmarshal(raw, &v)).To(Succeed())
		Expect(v.Delegation).To(BeEmpty())
		Expect(box.all()).To(BeEmpty())
		Expect(chats.Load()).To(BeZero())
	})

	It("stops at once when the person takes the delegation back or the grant is revoked", func() {
		d, err := store.Put(context.Background(), alice, addonID, "b-alice", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = call("link", alice, nil)
		Expect(err).NotTo(HaveOccurred())

		grant.revoked.Store(true)
		_, err = call("start", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		answer("Hold")
		s := waitDone()
		Expect(s.Refusals).To(HaveLen(1))
		Expect(s.Refusals[0]).To(HavePrefix("model.chat: "))
		Expect(chats.Load()).To(BeZero())
		grant.revoked.Store(false)

		Expect(store.Delete(context.Background(), alice, addonID)).To(Succeed())
		_, err = call("start", alice, map[string]any{"delegation": d.ID})
		Expect(err).NotTo(HaveOccurred())
		s = waitDone()
		Expect(s.Refusals).To(Equal([]string{"connector.notify: " + contract.HostScope}))
		Expect(box.all()).To(HaveLen(1), "only the message before the delegation was taken back")
	})

	It("refuses a delegation that names a connection of another person", func() {
		// A delegation that names a binding the person does not own.
		d, err := store.Put(context.Background(), alice, addonID, "b-bob", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = call("start", alice, map[string]any{"delegation": d.ID})
		Expect(err).NotTo(HaveOccurred())
		s := waitDone()
		Expect(s.Refusals).To(Equal([]string{"connector.notify: " + contract.HostScope}))
		Expect(box.all()).To(BeEmpty())
	})

	It("runs the person's agent, follows the run and sends the reply to the person's connection", func() {
		_, err := store.Put(context.Background(), alice, addonID, "b-alice", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		d, err := store.SetAgent(context.Background(), alice, addonID, "ag1", delegations.AgentChoice{Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "h"}}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		raw, err := call("link", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		var v contract.DelegationView
		Expect(json.Unmarshal(raw, &v)).To(Succeed())
		Expect(v.Agent).To(Equal(&contract.DelegationAgent{Name: "Researcher", Tools: 1}))

		_, err = call("run", alice, map[string]any{"input": "Summarize the orders.", "post": true})
		Expect(err).NotTo(HaveOccurred())
		s := waitDone()
		Expect(s.Refusals).To(BeEmpty())
		Expect(s.Run).NotTo(BeNil())
		Expect(s.Run.Status).To(Equal(contract.AgentRunDone))
		Expect(s.Run.Reply).To(Equal("3 orders and 1 refund."))
		Expect(s.Run.Agent).To(Equal("Researcher"))
		Expect(agents.owners).To(Equal([]string{alice}))
		Expect(agents.starts[0].Delegation).To(Equal(d.ID))
		Expect(agents.starts[0].Input).To(Equal("Summarize the orders."))
		Eventually(box.all, 10*time.Second, 100*time.Millisecond).Should(HaveLen(1))
		Expect(box.all()[0].Text).To(Equal("3 orders and 1 refund."))
		Expect(box.all()[0].Binding.ID).To(Equal("b-alice"))
	})

	It("refuses a run when no agent is chosen, the agent is gone or the grant does not cover it", func() {
		_, err := store.Put(context.Background(), alice, addonID, "b-alice", "m1", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = call("link", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		_, err = call("run", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		s := waitDone()
		Expect(s.Refusals).To(Equal([]string{"agent.run: " + contract.HostConflict}))

		_, err = store.SetAgent(context.Background(), alice, addonID, "ag1", delegations.AgentChoice{}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		grant.revoked.Store(true)
		_, err = call("run", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		s = waitDone()
		Expect(s.Refusals).To(HaveLen(1))
		Expect(s.Refusals[0]).To(HavePrefix("agent.run: "))
		grant.revoked.Store(false)

		agents.gone.Store(true)
		_, err = call("run", alice, nil)
		Expect(err).NotTo(HaveOccurred())
		s = waitDone()
		Expect(s.Refusals).To(Equal([]string{"agent.run: " + contract.HostConflict}))
		Expect(agents.starts).To(BeEmpty())
		Expect(box.all()).To(BeEmpty())
	})
})
