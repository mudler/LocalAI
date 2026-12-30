package promptcachesvc_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
)

// pullIndex is the index of the central store.
type pullIndex struct {
	mu      sync.Mutex
	entries []workerctl.PromptCacheEntryRef
	err     error
	queries []string

	routes   []string // node/model/namespace
	routeErr error
	refuse   map[string]bool // entry names
	grantErr error
	grants   []string // nodes
}

func (i *pullIndex) Routed(_ context.Context, nodeID, model16, nsid string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.routes = append(i.routes, nodeID+"/"+model16+"/"+nsid)
	return i.routeErr
}

func (i *pullIndex) Grant(_ context.Context, nodeID string, refs []workerctl.PromptCacheEntryRef) ([]workerctl.PromptCacheEntryRef, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.grants = append(i.grants, nodeID)
	if i.grantErr != nil {
		return nil, i.grantErr
	}
	var out []workerctl.PromptCacheEntryRef
	for _, e := range refs {
		if !i.refuse[e.Name] {
			e.URL = "/" + nodeID + "/" + e.Name
			out = append(out, e)
		}
	}
	return out, nil
}

func (i *pullIndex) Candidates(_ context.Context, model16, nsid string, limit int) ([]workerctl.PromptCacheEntryRef, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.queries = append(i.queries, fmt.Sprintf("%s/%s/%d", model16, nsid, limit))
	return i.entries, i.err
}

type sentPull struct {
	node    string
	req     workerctl.PromptCachePullRequest
	timeout time.Duration
}

// pullNodes are the workers a pull is sent to.
type pullNodes struct {
	mu    sync.Mutex
	sent  []sentPull
	reply workerctl.PromptCachePullReply
	err   error
	block chan struct{}
}

func (n *pullNodes) PromptCachePull(_ context.Context, node string, req workerctl.PromptCachePullRequest, timeout time.Duration) (*workerctl.PromptCachePullReply, error) {
	n.mu.Lock()
	n.sent = append(n.sent, sentPull{node, req, timeout})
	reply, err, block := n.reply, n.err, n.block
	n.mu.Unlock()
	if block != nil {
		<-block
	}
	if err != nil {
		return nil, err
	}
	return &reply, nil
}

func (n *pullNodes) calls() []sentPull {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]sentPull(nil), n.sent...)
}

var _ = Describe("Puller", func() {
	var (
		index  *pullIndex
		nodes  *pullNodes
		on     bool
		seqErr error
		now    time.Time
		puller *promptcachesvc.Puller
		ctx    context.Context
	)

	BeforeEach(func() {
		index = &pullIndex{entries: []workerctl.PromptCacheEntryRef{{Backend: "llama-cpp", ModelDir: "d", Name: "new"}, {Backend: "llama-cpp", ModelDir: "d", Name: "old"}}}
		nodes = &pullNodes{reply: workerctl.PromptCachePullReply{Outcome: "pulled"}}
		on, seqErr, now = true, nil, time.Now()
		puller = promptcachesvc.NewPuller(index, nodes, func() bool { return on },
			func(context.Context) (int64, error) { return 7, seqErr })
		puller.Now = func() time.Time { return now }
		ctx = distributedhdr.WithPromptCacheHint(context.Background(), distributedhdr.PromptCacheHint{NSID: "ns", PromptTokens: 1234})
	})

	It("sends the candidates, the prompt length, the last purge and the limits", func() {
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(index.queries).To(Equal([]string{"m16/ns/16"}))
		Expect(nodes.calls()).To(Equal([]sentPull{{
			node:    "w1",
			timeout: 12 * time.Second,
			req: workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{
				{Backend: "llama-cpp", ModelDir: "d", Name: "new", URL: "/w1/new"},
				{Backend: "llama-cpp", ModelDir: "d", Name: "old", URL: "/w1/old"},
			}, PromptTokens: 1234, MaxWaitMs: 10000, PurgeSeq: 7},
		}}))
	})

	It("records the node of every request that may use the copy, whatever comes of the pull", func() {
		index.entries = nil
		puller.BeforeInference(ctx, "w1", "m16")
		nodes.err = context.DeadlineExceeded
		index.entries = []workerctl.PromptCacheEntryRef{{Name: "new"}}
		puller.BeforeInference(ctx, "w1", "m16")
		puller.BeforeInference(ctx, "w1", "m16") // the node rests
		index.routeErr = errors.New("the database is down")
		nodes.err = nil
		puller.BeforeInference(ctx, "w2", "m16")
		Expect(index.routes).To(Equal([]string{"w1/m16/ns", "w1/m16/ns", "w1/m16/ns", "w2/m16/ns"}))
		Expect(nodes.calls()).To(HaveLen(2), "a record that fails costs a copy, not the pull")

		puller.BeforeInference(context.Background(), "w1", "m16") // such as a zero-retention request
		on = false
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(index.routes).To(HaveLen(4))
	})

	It("sends only the entries the store grants to the node", func() {
		index.refuse = map[string]bool{"new": true}
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(1))
		Expect(nodes.calls()[0].req.Entries).To(Equal([]workerctl.PromptCacheEntryRef{
			{Backend: "llama-cpp", ModelDir: "d", Name: "old", URL: "/w1/old"}}))
	})

	It("sends no verb when nothing is granted, and tries again at the next request", func() {
		index.refuse = map[string]bool{"new": true, "old": true}
		puller.BeforeInference(ctx, "w1", "m16")
		index.refuse, index.grantErr = nil, errors.New("the database is down")
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(BeEmpty())
		index.grantErr = nil
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(1))
	})

	It("grants nothing for a pull it does not send", func() {
		puller.BeforeInference(ctx, "w1", "m16")
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(index.grants).To(Equal([]string{"w1"}))
	})

	It("queries nothing without a hint", func() {
		puller.BeforeInference(context.Background(), "w1", "m16")
		Expect(index.queries).To(BeEmpty())
		Expect(nodes.calls()).To(BeEmpty())
	})

	It("queries nothing when the cluster copy is off", func() {
		on = false
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(index.queries).To(BeEmpty())
		Expect(nodes.calls()).To(BeEmpty())
	})

	It("sends no verb without a candidate", func() {
		index.entries = nil
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(index.queries).To(HaveLen(1))
		Expect(nodes.calls()).To(BeEmpty())
	})

	It("asks a node once in ten minutes for the same newest entry", func() {
		puller.BeforeInference(ctx, "w1", "m16")
		now = now.Add(9 * time.Minute)
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(1))

		puller.BeforeInference(ctx, "w2", "m16")
		Expect(nodes.calls()).To(HaveLen(2), "another node")

		index.entries = append([]workerctl.PromptCacheEntryRef{{Backend: "llama-cpp", ModelDir: "d", Name: "newer"}}, index.entries...)
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(3), "a newer entry")

		now = now.Add(11 * time.Minute)
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(4), "after ten minutes")
	})

	It("asks again soon after a refusal, such as a purge the worker has not applied", func() {
		nodes.reply = workerctl.PromptCachePullReply{Outcome: "refused", Reason: "purges_pending"}
		puller.BeforeInference(ctx, "w1", "m16")
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(1))
		now = now.Add(31 * time.Second)
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(2))
	})

	It("does not ask a node that does not serve the verb again for ten minutes", func() {
		nodes.err = fmt.Errorf("%w: no responders", workerctl.ErrNoRoute)
		puller.BeforeInference(ctx, "old", "m16")
		index.entries[0].Name = "newer"
		puller.BeforeInference(ctx, "old", "m16")
		puller.BeforeInference(ctx, "old", "other-model")
		Expect(nodes.calls()).To(HaveLen(1))
		Expect(index.queries).To(HaveLen(1))
		now = now.Add(10*time.Minute + time.Second)
		puller.BeforeInference(ctx, "old", "m16")
		Expect(nodes.calls()).To(HaveLen(2))
	})

	It("leaves a node whose call failed alone for a minute", func() {
		nodes.err = context.DeadlineExceeded
		puller.BeforeInference(ctx, "w1", "m16")
		puller.BeforeInference(ctx, "w1", "other-model")
		Expect(nodes.calls()).To(HaveLen(1))
		now = now.Add(61 * time.Second)
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(2))
	})

	It("returns at once when the request is cancelled, also from a call that ignores it", func() {
		nodes.block = make(chan struct{})
		defer close(nodes.block)
		cancelled, cancel := context.WithCancel(ctx)
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			puller.BeforeInference(cancelled, "w1", "m16")
		}()
		Eventually(nodes.calls).Should(HaveLen(1))
		Consistently(returned, "50ms").ShouldNot(BeClosed())
		cancel()
		Eventually(returned, "1s").Should(BeClosed())
	})

	It("lets the request go on after a database error, and asks at the next one", func() {
		index.err = errors.New("the database is down")
		puller.BeforeInference(ctx, "w1", "m16")
		index.err, seqErr = nil, errors.New("the database is down")
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(BeEmpty())
		seqErr = nil
		puller.BeforeInference(ctx, "w1", "m16")
		Expect(nodes.calls()).To(HaveLen(1))
	})

	It("sends one verb for requests that arrive together", func() {
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() { puller.BeforeInference(ctx, "w1", "m16") })
		}
		wg.Wait()
		Expect(nodes.calls()).To(HaveLen(1))
	})

	It("keeps at most 10 000 keys and forgets no more than it must", func() {
		for i := range 10_001 {
			puller.BeforeInference(ctx, fmt.Sprintf("n%d", i), "m16")
		}
		for i := range 10_001 {
			puller.BeforeInference(ctx, fmt.Sprintf("n%d", i), "m16")
		}
		repeated := len(nodes.calls()) - 10_001
		Expect(repeated).To(BeNumerically(">=", 1))
		Expect(repeated).To(BeNumerically("<", 10_001))
	})
})
