// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/studio"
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
		Expect(err.Error()).To(Equal("the chats are off on this server"))
		_, err = r.Place(context.Background(), "ann", "c1")
		Expect(err).To(MatchError("the chats are off on this server"))
		_, err = r.Post(context.Background(), "ann", hostops.ConversationMessage{})
		Expect(err).To(MatchError("the chats are off on this server"))
		_, err = r.Chat(context.Background(), "ann", []byte(`{}`))
		Expect(err).To(MatchError("the chats are off on this server"))
		_, found := r.AgentName(context.Background(), "ann", "ag")
		Expect(found).To(BeFalse())
	})

	It("maps the errors of the operations to the errors of a combined process", func() {
		for _, e := range []error{hostops.ErrNotFound, hostops.ErrAgentGone, hostops.ErrRunNotFound, hostops.ErrToolNotAllowed, hostops.ErrToolWrites} {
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

	Describe("the replicas it may go to", func() {
		It("leaves out the caller and the chat workers", func() {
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

		It("is empty when no frontend is live", func() {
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
