// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/carrier"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/tunnel"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// fakeQueue is the owner's bus: one request goes to a frontend, or fails.
type fakeQueue struct {
	serve   func(data []byte) []byte
	err     error
	subject string
	timeout time.Duration
}

func (f *fakeQueue) RequestQueue(subject string, data []byte, timeout time.Duration, _ func([]byte) bool) ([]byte, error) {
	f.subject, f.timeout = subject, timeout
	if f.err != nil {
		return nil, f.err
	}
	return f.serve(data), nil
}

var _ = Describe("the host operations that a dedicated add-on owner hands to a frontend", func() {
	// frontend is a process that runs no chats, which answers every operation
	// with the refusal of the chats being off: enough to prove the round trip.
	frontend := func(a *Application) *fakeQueue {
		return &fakeQueue{serve: func(data []byte) []byte {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			out, err := json.Marshal(a.serveAddonHostOp(ctx, data))
			Expect(err).NotTo(HaveOccurred())
			return out
		}}
	}

	It("sends the person and the arguments on the subject of the forward", func() {
		var got hostOpRequest
		q := &fakeQueue{serve: func(data []byte) []byte {
			Expect(json.Unmarshal(data, &got)).To(Succeed())
			out, _ := json.Marshal(hostOpReply{Body: json.RawMessage(`"run-1"`)})
			return out
		}}
		id, err := addonRemoteOps{bus: q}.Start(context.Background(), "ann", hostops.AgentRunStart{Delegation: "d1", AddonID: "notes", AgentID: "ag"})
		Expect(err).NotTo(HaveOccurred())
		Expect(id).To(Equal("run-1"))
		Expect(q.subject).To(Equal(messaging.SubjectAddonHostOp))
		Expect(got.Op).To(Equal("agent.start"))
		Expect(got.Owner).To(Equal("ann"), "the person of the delegation, as the owner read it from the record")
		var in hostops.AgentRunStart
		Expect(json.Unmarshal(got.Body, &in)).To(Succeed())
		Expect(in.AgentID).To(Equal("ag"))
	})

	It("keeps the refusals of the frontend that the add-on may read", func() {
		a := &Application{applicationConfig: &config.ApplicationConfig{}}
		r := addonRemoteOps{bus: frontend(a)}
		_, err := r.Start(context.Background(), "ann", hostops.AgentRunStart{})
		Expect(errors.Is(err, hostops.ErrConflict)).To(BeTrue(), "got %v", err)
		Expect(err.Error()).To(Equal(errForwardRefused), "a start that names no delegation is not served")
		_, err = r.Place(context.Background(), "ann", "c1")
		Expect(err).To(MatchError("the chats are off on this server"))
		_, err = r.Chat(context.Background(), "ann", []byte(`{}`))
		Expect(err).To(MatchError("the chats are off on this server"))
		_, found, err := r.AgentName(context.Background(), "ann", "ag")
		Expect(found).To(BeFalse())
		Expect(err).NotTo(HaveOccurred(), "the frontend answered: it knows no such agent")
	})

	It("asks a frontend for the resource limit of an agent, for one add-on, and reads none as none", func() {
		var got hostOpRequest
		var ids hostOpIDs
		reply := `{"limit":{"resources":[{"resourceId":"r1","mode":"write"}]}}`
		q := &fakeQueue{serve: func(data []byte) []byte {
			Expect(json.Unmarshal(data, &got)).To(Succeed())
			Expect(json.Unmarshal(got.Body, &ids)).To(Succeed())
			out, _ := json.Marshal(hostOpReply{Body: json.RawMessage(reply)})
			return out
		}}
		r := addonRemoteOps{bus: q}
		lim, err := r.AgentLimit(context.Background(), "ann", "ag", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Op).To(Equal("agent.limit"))
		Expect(got.Owner).To(Equal("ann"))
		Expect(ids).To(Equal(hostOpIDs{AgentID: "ag", AddonID: "notes"}))
		Expect(lim).To(Equal(&contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "write"}}}))
		reply = `{}`
		lim, err = r.AgentLimit(context.Background(), "ann", "ag", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(lim).To(BeNil())
		var long []contract.AgentLimitEntry
		for i := 0; i <= contract.MaxAgentLimitEntries; i++ {
			long = append(long, contract.AgentLimitEntry{ResourceID: fmt.Sprintf("r%03d", i), Mode: "read"})
		}
		b, _ := json.Marshal(hostOpLimit{Limit: &contract.AgentLimit{Resources: long}})
		reply = string(b)
		lim, err = r.AgentLimit(context.Background(), "ann", "ag", "notes")
		Expect(err).To(MatchError(contract.ErrAgentLimitInvalid), "a limit that cannot be sent is not read as no limit")
		Expect(lim).To(BeNil())
		_, err = addonRemoteOps{bus: &fakeQueue{err: messaging.ErrNoResponders}}.AgentLimit(context.Background(), "ann", "ag", "notes")
		Expect(err).To(MatchError(ContainSubstring("no frontend answered")), "an outage is not read as no limit")
	})

	It("maps the errors of the operations to the errors of a combined process", func() {
		for _, e := range []error{hostops.ErrNotFound, hostops.ErrAgentGone, hostops.ErrAgentPaused, hostops.ErrRunNotFound, hostops.ErrToolNotAllowed, hostops.ErrToolWrites} {
			got := decodeHostOpError(*encodeHostOpError("t", e))
			Expect(errors.Is(got, e)).To(BeTrue(), "%v", e)
		}
		bad := decodeHostOpError(*encodeHostOpError("t", errors.Join(hostops.ErrBadRequest)))
		Expect(errors.Is(bad, hostops.ErrBadRequest)).To(BeTrue())
		chat := decodeHostOpError(*encodeHostOpError("t", &studio.AddonChatRefusal{Status: 429}))
		Expect(chat).To(Equal(hostops.ChatRefusal(429, "", false)))
		// A failure that is not a refusal is an outage and never leaks its text.
		out := decodeHostOpError(*encodeHostOpError("t", errors.New("open /srv/secret/path: denied")))
		Expect(errors.Is(out, hostops.ErrConflict)).To(BeFalse())
		Expect(out.Error()).NotTo(ContainSubstring("secret"))
	})

	It("tells the add-on what to do when no frontend answers, without waiting", func() {
		for _, e := range []error{messaging.ErrNoResponders, messaging.ErrNotDelivered} {
			r := addonRemoteOps{bus: &fakeQueue{err: e}}
			start := time.Now()
			_, err := r.Start(context.Background(), "ann", hostops.AgentRunStart{})
			Expect(time.Since(start)).To(BeNumerically("<", time.Second))
			Expect(errors.Is(err, hostops.ErrConflict)).To(BeTrue(), "a refusal the person can act on, got %v", err)
			Expect(err.Error()).To(And(ContainSubstring("no frontend answered"), ContainSubstring("same cluster")))
		}
	})

	It("bounds the wait by the deadline of the call, and never past its own budget", func() {
		q := &fakeQueue{serve: func([]byte) []byte { out, _ := json.Marshal(hostOpReply{}); return out }}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := addonRemoteOps{bus: q}.Going(ctx, "ann", "d1")
		Expect(err).NotTo(HaveOccurred())
		Expect(q.timeout).To(BeNumerically("<=", 5*time.Second))
		_, err = addonRemoteOps{bus: q}.Going(context.Background(), "ann", "d1")
		Expect(err).NotTo(HaveOccurred())
		Expect(q.timeout).To(Equal(hostOpShortTimeout))
		expired, done := context.WithTimeout(context.Background(), time.Nanosecond)
		defer done()
		time.Sleep(time.Millisecond)
		_, err = addonRemoteOps{bus: q}.Going(expired, "ann", "d1")
		Expect(err).To(HaveOccurred(), "an expired call is not sent")
	})

	It("fails closed on an unknown time-out or transport error", func() {
		_, err := addonRemoteOps{bus: &fakeQueue{err: errors.New("peer closed")}}.Going(context.Background(), "ann", "d1")
		Expect(err).To(HaveOccurred())
		Expect(errors.Is(err, hostops.ErrConflict)).To(BeFalse())
	})

	It("refuses a request with no person or an operation it does not know", func() {
		a := &Application{applicationConfig: &config.ApplicationConfig{}}
		r := a.serveAddonHostOp(context.Background(), []byte(`{"op":"agent.start"}`))
		Expect(r.Err).NotTo(BeNil())
		Expect(r.Err.Kind).To(Equal(hostOpKindBad))
		r = a.serveAddonHostOp(context.Background(), []byte(`{"op":"nope","owner":"ann"}`))
		Expect(r.Err.Kind).To(Equal(hostOpKindBad))
		r = a.serveAddonHostOp(context.Background(), []byte(`not json`))
		Expect(r.Err.Kind).To(Equal(hostOpKindBad))
		r = a.serveAddonHostOp(context.Background(), []byte(`{"op":"agent.start","owner":"ann","body":"x"}`))
		Expect(r.Err.Kind).To(Equal(hostOpKindBad))
	})

	It("takes no forward on the owner itself or without distributed mode", func() {
		owner := &Application{applicationConfig: &config.ApplicationConfig{Addons: config.AddonConfig{DedicatedOwner: true}}}
		Expect(owner.ServeAddonHostOps()).To(Succeed())
		Expect(owner.addonHostOpSub).To(BeNil())
		single := &Application{applicationConfig: &config.ApplicationConfig{}}
		Expect(single.ServeAddonHostOps()).To(Succeed())
		Expect(single.addonHostOpSub).To(BeNil())
	})

	It("does not hide an outage as a deleted agent", func() {
		r := addonRemoteOps{bus: &fakeQueue{err: messaging.ErrNoResponders}}
		name, found, err := r.AgentName(context.Background(), "ann", "ag")
		Expect(name).To(BeEmpty())
		Expect(found).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("no frontend answered")))
	})

	It("carries the privacy level of the call to the frontend", func() {
		var got hostOpRequest
		q := &fakeQueue{serve: func(data []byte) []byte {
			Expect(json.Unmarshal(data, &got)).To(Succeed())
			out, _ := json.Marshal(hostOpReply{Body: json.RawMessage(`{"ok":true,"output":"x"}`)})
			return out
		}}
		ctx := privacy.WithLevel(context.Background(), privacy.ZeroRetention)
		_, err := addonRemoteOps{bus: q}.CallTool(ctx, "ann", hostops.ToolCall{Delegation: "d1", AddonID: "notes", AgentID: "ag", Tool: "t"})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Privacy).To(Equal(privacy.ZeroRetention))
		// The frontend runs the operation at that level, and never lower.
		Expect(privacy.FromContext(forwardedContext(context.Background(), got))).To(Equal(privacy.ZeroRetention))
		Expect(privacy.FromContext(forwardedContext(privacy.WithLevel(context.Background(), privacy.MemoryOff), hostOpRequest{}))).To(Equal(privacy.MemoryOff))
		// A call at the normal level adds nothing.
		got = hostOpRequest{}
		_, err = addonRemoteOps{bus: q}.CallTool(context.Background(), "ann", hostops.ToolCall{})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Privacy).To(Equal(privacy.Normal))
	})

	Describe("a call that changes something", func() {
		It("is never sent twice, and says the outcome is unknown", func() {
			q := &countingQueue{err: errors.New("stream closed after the request was written")}
			r := addonRemoteOps{bus: q}
			_, err := r.Start(context.Background(), "ann", hostops.AgentRunStart{})
			Expect(errors.Is(err, hostops.ErrConflict)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring("may have run"))
			_, _, err = r.Post(context.Background(), "ann", hostops.ConversationMessage{})
			Expect(err.Error()).To(ContainSubstring("may have run"))
			Expect(q.calls.Load()).To(Equal(int32(2)), "one request for each call")
		})

		It("reads as an ordinary failure for a call that only reads", func() {
			q := &countingQueue{err: errors.New("stream closed")}
			_, err := addonRemoteOps{bus: q}.Going(context.Background(), "ann", "d1")
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).NotTo(ContainSubstring("may have run"))
		})
	})

	Describe("through the queue of the peer link", func() {
		newBus := func(members []string, peers carrier.PeerRequester) messaging.ProcessReplies {
			bus, err := carrier.NewPeerReplies(carrier.PeerRepliesOptions{
				Self: "owner", Peers: peers, Local: tunnel.NewReplies("owner", messaging.MaxBroadcastBytes),
				Queues: map[string]carrier.QueueMembers{messaging.SubjectAddonHostOp: func(context.Context) ([]string, error) { return members, nil }},
			})
			Expect(err).NotTo(HaveOccurred())
			return bus
		}

		It("refuses at once, with what to do, when no frontend is live", func() {
			peers := &fakePeers{}
			start := time.Now()
			_, err := addonRemoteOps{bus: newBus(nil, peers)}.Start(context.Background(), "ann", hostops.AgentRunStart{})
			Expect(time.Since(start)).To(BeNumerically("<", time.Second))
			Expect(errors.Is(err, hostops.ErrConflict)).To(BeTrue(), "got %v", err)
			Expect(err.Error()).To(And(ContainSubstring("no frontend answered"), ContainSubstring("same cluster")))
			Expect(peers.calls.Load()).To(BeZero())
		})

		It("moves past a frontend that serves nothing, to one that answers", func() {
			peers := &fakePeers{reply: func(target string) ([]byte, error) {
				if target == "fe-1" {
					return nil, tunnel.ErrNoResponder
				}
				out, _ := json.Marshal(hostOpReply{Body: json.RawMessage(`"run-9"`)})
				return out, nil
			}}
			id, err := addonRemoteOps{bus: newBus([]string{"fe-1", "fe-2"}, peers)}.Start(context.Background(), "ann", hostops.AgentRunStart{})
			Expect(err).NotTo(HaveOccurred())
			Expect(id).To(Equal("run-9"))
		})

		It("does not try a second frontend once the request was written and no answer came", func() {
			peers := &fakePeers{reply: func(string) ([]byte, error) { return nil, errors.New("the stream broke after the request was written") }}
			_, err := addonRemoteOps{bus: newBus([]string{"fe-1", "fe-2", "fe-3"}, peers)}.Start(context.Background(), "ann", hostops.AgentRunStart{})
			Expect(err).To(MatchError(ContainSubstring("may have run")))
			Expect(peers.calls.Load()).To(Equal(int32(1)), "a second run would start twice")
		})
	})

	Describe("the frontend, which reads the delegation again", func() {
		var a *Application
		var id string
		BeforeEach(func() {
			a = &Application{applicationConfig: &config.ApplicationConfig{DataPath: GinkgoT().TempDir()}}
			store, err := a.AddonDelegationsStore()
			Expect(err).NotTo(HaveOccurred())
			d, err := store.SetAgents(context.Background(), "ann", "notes", []delegations.DelegatedAgent{{Agent: "ag1"}}, time.Now(), delegations.AllowToolCalls())
			Expect(err).NotTo(HaveOccurred())
			id = d.ID
			_, err = store.SetAgents(context.Background(), "ann", "plain", []delegations.DelegatedAgent{{Agent: "ag1"}}, time.Now())
			Expect(err).NotTo(HaveOccurred())
		})
		serve := func(op, owner string, body any) *hostOpError {
			raw, _ := json.Marshal(body)
			data, _ := json.Marshal(hostOpRequest{Op: op, Owner: owner, Body: raw})
			return a.serveAddonHostOp(context.Background(), data).Err
		}
		refused := func(e *hostOpError) {
			GinkgoHelper()
			Expect(e).NotTo(BeNil())
			Expect(e.Kind).To(Equal(hostOpKindRefusal))
			Expect(e.Message).To(Equal(errForwardRefused))
		}
		// passed: the check let it through, and the chats being off is what stops it.
		passed := func(e *hostOpError) {
			GinkgoHelper()
			Expect(e).NotTo(BeNil())
			Expect(e.Message).To(Or(Equal("the chats are off on this server"), Equal("the runs of this add-on cannot be counted now; try again later")))
		}

		It("starts a run of the person's own delegation, for an agent it names", func() {
			passed(serve("agent.start", "ann", hostops.AgentRunStart{Delegation: id, AddonID: "notes", AgentID: "ag1"}))
		})
		It("refuses a delegation of another person", func() {
			refused(serve("agent.start", "bob", hostops.AgentRunStart{Delegation: id, AddonID: "notes", AgentID: "ag1"}))
			refused(serve("agent.state", "bob", hostOpIDs{Delegation: id, RunID: "r"}))
			refused(serve("agent.going", "bob", hostOpIDs{Delegation: id}))
			refused(serve("agent.tools", "bob", hostOpIDs{Delegation: id, AgentID: "ag1"}))
		})
		It("refuses another add-on, an unknown delegation and an agent the delegation does not name", func() {
			refused(serve("agent.start", "ann", hostops.AgentRunStart{Delegation: id, AddonID: "other", AgentID: "ag1"}))
			refused(serve("agent.start", "ann", hostops.AgentRunStart{Delegation: "nope", AddonID: "notes", AgentID: "ag1"}))
			refused(serve("agent.start", "ann", hostops.AgentRunStart{Delegation: "", AddonID: "notes", AgentID: "ag1"}))
			refused(serve("agent.start", "ann", hostops.AgentRunStart{Delegation: id, AddonID: "notes", AgentID: "ag2"}))
		})
		It("holds tool.call to the same rules, and to the person's consent to tool calls", func() {
			call := hostops.ToolCall{Delegation: id, AddonID: "notes", AgentID: "ag1", Tool: "t"}
			passed(serve("tool.call", "ann", call))
			refused(serve("tool.call", "bob", call))
			refused(serve("tool.call", "ann", hostops.ToolCall{Delegation: id, AddonID: "notes", AgentID: "ag2", Tool: "t"}))
			store, _ := a.AddonDelegationsStore()
			plain, _, _ := store.Get(context.Background(), "ann", "plain")
			refused(serve("tool.call", "ann", hostops.ToolCall{Delegation: plain.ID, AddonID: "plain", AgentID: "ag1", Tool: "t"}))
		})
		It("lets only a delegation that allows conversations post into them", func() {
			refused(serve("conversation.post", "ann", hostOpPost{In: hostops.ConversationMessage{AddonID: "notes"}}))
			refused(serve("conversation.post", "bob", hostOpPost{In: hostops.ConversationMessage{AddonID: "notes"}}))
			store, _ := a.AddonDelegationsStore()
			_, err := store.SetAgents(context.Background(), "ann", "talk", nil, time.Now(), delegations.AllowConversations())
			Expect(err).NotTo(HaveOccurred())
			passed(serve("conversation.post", "ann", hostOpPost{In: hostops.ConversationMessage{AddonID: "talk"}}))
		})
	})

	Describe("a start that arrives twice", func() {
		It("starts one run for the same request, also when both are in flight", func() {
			var m startMemo
			var started atomic.Int32
			release := make(chan struct{})
			start := func() (string, error) {
				started.Add(1)
				<-release
				return "run-1", nil
			}
			var wg sync.WaitGroup
			got := make([]string, 2)
			for i := range got {
				wg.Add(1)
				go func() {
					defer wg.Done()
					got[i], _ = m.do("ann|d1|notes/op1", time.Now(), start)
				}()
			}
			Eventually(started.Load).Should(Equal(int32(1)))
			close(release)
			wg.Wait()
			Expect(got).To(Equal([]string{"run-1", "run-1"}))
			again, err := m.do("ann|d1|notes/op1", time.Now(), start)
			Expect(err).NotTo(HaveOccurred())
			Expect(again).To(Equal("run-1"))
			Expect(started.Load()).To(Equal(int32(1)))
		})
		It("starts another for another request, and again after a failure", func() {
			var m startMemo
			n := 0
			next := func() (string, error) { n++; return "run-" + string(rune('0'+n)), nil }
			a, _ := m.do("k1", time.Now(), next)
			b, _ := m.do("k2", time.Now(), next)
			Expect(a).NotTo(Equal(b))
			_, err := m.do("k3", time.Now(), func() (string, error) { return "", errors.New("no") })
			Expect(err).To(HaveOccurred())
			c, err := m.do("k3", time.Now(), next)
			Expect(err).NotTo(HaveOccurred())
			Expect(c).NotTo(BeEmpty())
			// No key means no memory.
			x, _ := m.do("", time.Now(), next)
			y, _ := m.do("", time.Now(), next)
			Expect(x).NotTo(Equal(y))
			// An old entry is forgotten.
			old, _ := m.do("k4", time.Now().Add(-time.Hour), next)
			fresh, _ := m.do("k4", time.Now(), next)
			Expect(fresh).NotTo(Equal(old))
		})
	})

	Describe("the replicas it may go to", func() {
		It("leaves out the caller and the chat workers", Label("needs-cgo-sqlite"), func() {
			db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			Expect(err).NotTo(HaveOccurred())
			reg, err := nodes.NewNodeRegistry(db)
			Expect(err).NotTo(HaveOccurred())
			n, err := registerChatWorkerNode(context.Background(), reg, "chat-a", "replica-w", time.Hour)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(n.stop)
			live := func(context.Context) ([]string, error) { return []string{"owner", "replica-w", "fe-1", "fe-2"}, nil }
			got, err := addonHostOpInstances(reg, live, "owner")(context.Background())
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(ConsistOf("fe-1", "fe-2"))
		})

		It("is empty when no frontend is live", Label("needs-cgo-sqlite"), func() {
			db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			Expect(err).NotTo(HaveOccurred())
			reg, err := nodes.NewNodeRegistry(db)
			Expect(err).NotTo(HaveOccurred())
			got, err := addonHostOpInstances(reg, func(context.Context) ([]string, error) { return []string{"owner"}, nil }, "owner")(context.Background())
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(BeEmpty())
		})
	})
})

// countingQueue counts the requests it gets and answers each with err.
type countingQueue struct {
	err   error
	calls atomic.Int32
}

func (q *countingQueue) RequestQueue(string, []byte, time.Duration, func([]byte) bool) ([]byte, error) {
	q.calls.Add(1)
	return nil, q.err
}

// fakePeers is the peer link under the queue of the owner.
type fakePeers struct {
	reply func(target string) ([]byte, error)
	calls atomic.Int32
}

func (f *fakePeers) Request(_ context.Context, target, _ string, _ []byte, _ int, _ time.Duration) ([]byte, error) {
	f.calls.Add(1)
	return f.reply(target)
}

var _ = Describe("the files of a conversation post that an add-on owner forwards", func() {
	It("sends the copies and gets what became of each", func() {
		var got hostOpPost
		q := &fakeQueue{serve: func(data []byte) []byte {
			var req hostOpRequest
			Expect(json.Unmarshal(data, &req)).To(Succeed())
			Expect(json.Unmarshal(req.Body, &got)).To(Succeed())
			body, _ := json.Marshal(hostOpQueued{Queued: true, Files: []contract.MessageFileResult{{Name: "a.txt", State: contract.MessageFileSending}}})
			out, _ := json.Marshal(hostOpReply{Body: body})
			return out
		}}
		files := []connectors.OutboundFile{{Name: "a.txt", Key: "k", Size: 1}}
		queued, res, err := addonRemoteOps{bus: q}.Post(context.Background(), "ann", hostops.ConversationMessage{Files: files})
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeTrue())
		Expect(got.In.Files).To(Equal(files))
		Expect(res).To(Equal([]contract.MessageFileResult{{Name: "a.txt", State: contract.MessageFileSending}}))
		Expect(q.timeout).To(Equal(hostOpToolTimeout), "reading the copies takes longer than a plain post")
	})

	It("keeps an unknown outcome of the frontend unknown, so the owner leaves the copies", func() {
		sent := hostops.UnknownOutcome("went, but is not in the conversation")
		err := decodeHostOpError(*encodeHostOpError("conversation.post", sent))
		Expect(err).To(MatchError(hostops.ErrOutcomeUnknown))
		Expect(err).To(MatchError(hostops.ErrConflict))
		Expect(err.Error()).To(Equal(sent.Error()))
	})
})
