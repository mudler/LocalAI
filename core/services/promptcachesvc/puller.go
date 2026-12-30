package promptcachesvc

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	"github.com/mudler/xlog"
)

const (
	// maxPullCandidates is how many entries one promptcache.pull names.
	maxPullCandidates = 16
	// pullMaxWait is the longest a request waits on the worker for a pull.
	pullMaxWait = 10 * time.Second
	// pullCallTimeout leaves the worker time to answer after pullMaxWait.
	pullCallTimeout = 12 * time.Second
	// pullLookupTimeout bounds the reads of the database before a pull, so a
	// slow database does not hold up the request.
	pullLookupTimeout = 2 * time.Second

	// pullMemo is how long a node is not asked again for the same newest
	// entry, and how long a node that does not serve the verb is not asked.
	pullMemo = 10 * time.Minute
	// pullRetry is the memo of a pull the worker refused or failed: the
	// cause, such as a purge it has not applied yet, often ends soon.
	pullRetry = 30 * time.Second
	// pullNodeRest is how long a node whose call failed is not asked, so
	// that a node that hangs does not delay request after request.
	pullNodeRest = time.Minute
	// maxPullMemo bounds the memo.
	maxPullMemo = 10000
)

// The outcomes of PromptCachePullReply that are asked again soon.
const (
	pullRefused = "refused"
	pullError   = "error"
)

// Candidates is the central store as the Puller reads it.
type Candidates interface {
	// Routed records that a request of the namespace and model goes to the
	// node, which may then upload the entries of that user.
	Routed(ctx context.Context, nodeID, model16, nsid string) error
	// Candidates lists the entries of one model and namespace, newest first.
	// They carry no URL.
	Candidates(ctx context.Context, model16, nsid string, limit int) ([]workerctl.PromptCacheEntryRef, error)
	// Grant lets the node read refs for a while and returns the ones it may
	// fetch, in order, with their URL.
	Grant(ctx context.Context, nodeID string, refs []workerctl.PromptCacheEntryRef) ([]workerctl.PromptCacheEntryRef, error)
}

// PullSender sends promptcache.pull to one worker. It is
// nodes.PromptCacheControl; the carrier holder implements it.
type PullSender interface {
	PromptCachePull(ctx context.Context, nodeID string, req workerctl.PromptCachePullRequest, timeout time.Duration) (*workerctl.PromptCachePullReply, error)
}

type pullKey struct {
	node, model16, nsid  string
	backend, dir, newest string
}

// Puller records which node serves a request, and asks that node to fetch the
// entries of its namespace from the cluster copy. Nothing it meets fails the
// request.
//
// Multi-frontend: the memo is per instance on purpose. It only saves calls: a
// frontend that does not know what another one asked sends one more verb, and
// the worker answers that it has the entry.
type Puller struct {
	// Now is the clock of the memo; nil is time.Now.
	Now func() time.Time
	// NodeName gives the name of a node for the metrics; nil uses its id.
	NodeName func(id string) string

	candidates Candidates
	sender     PullSender
	enabled    func() bool
	lastSeq    func(context.Context) (int64, error)

	mu sync.Mutex
	// asked and resting hold when a pull, or a node, may be asked again.
	asked   map[pullKey]time.Time
	resting map[string]time.Time
}

// NewPuller returns a Puller. enabled reports whether the cluster copy is on
// and usable, lastSeq the last purge of the ledger.
func NewPuller(c Candidates, s PullSender, enabled func() bool, lastSeq func(context.Context) (int64, error)) *Puller {
	return &Puller{
		candidates: c, sender: s, enabled: enabled, lastSeq: lastSeq,
		asked: map[pullKey]time.Time{}, resting: map[string]time.Time{},
	}
}

func (p *Puller) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// BeforeInference runs between the choice of the node and the inference. It
// returns when the worker answers, which it does at once unless the pull is
// worth a wait, or when the request is cancelled.
func (p *Puller) BeforeInference(ctx context.Context, nodeID, model16 string) {
	hint, ok := distributedhdr.PromptCacheHintFrom(ctx)
	if !ok || ctx.Err() != nil || !p.enabled() {
		return
	}
	lookup, cancel := context.WithTimeout(ctx, pullLookupTimeout)
	defer cancel()
	if err := p.candidates.Routed(lookup, nodeID, model16, hint.NSID); err != nil && ctx.Err() == nil {
		xlog.Warn("prompt cache cluster copy: could not record the node of a request; its entry may stay on that node", "node", nodeID, "error", err)
	}
	if p.rests(nodeID) {
		return
	}
	entries, err := p.candidates.Candidates(lookup, model16, hint.NSID, maxPullCandidates)
	if err != nil {
		warnLookup(ctx, err)
		return
	}
	if len(entries) == 0 {
		return
	}
	key := pullKey{nodeID, model16, hint.NSID, entries[0].Backend, entries[0].ModelDir, entries[0].Name}
	if !p.claim(key) {
		return
	}
	granted, err := p.candidates.Grant(lookup, nodeID, entries[:min(len(entries), maxPullCandidates)])
	if err != nil || len(granted) == 0 {
		p.askAgainAt(key, time.Time{})
		if err != nil {
			warnLookup(ctx, err)
		}
		return
	}
	// Read last: a purge that lands after the grant then makes a worker that
	// has not applied it refuse the pull.
	seq, err := p.lastSeq(lookup)
	if err != nil {
		p.askAgainAt(key, time.Time{})
		warnLookup(ctx, err)
		return
	}
	req := workerctl.PromptCachePullRequest{
		Entries:      granted,
		PromptTokens: hint.PromptTokens,
		MaxWaitMs:    pullMaxWait.Milliseconds(),
		PurgeSeq:     seq,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Not cancelled with the request: the next turn needs the entry too,
		// and not every carrier can cut a call short.
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pullCallTimeout)
		defer cancel()
		p.pull(callCtx, key, req)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func warnLookup(ctx context.Context, err error) {
	if ctx.Err() == nil {
		xlog.Warn("prompt cache cluster copy: could not look up the entries of a request; it goes on without them", "error", err)
	}
}

func (p *Puller) pull(ctx context.Context, key pullKey, req workerctl.PromptCachePullRequest) {
	reply, err := p.sender.PromptCachePull(ctx, key.node, req, pullCallTimeout)
	p.count(ctx, key.node, reply, err)
	switch {
	case err != nil && isNoRoute(err):
		// No route also covers a worker older than the verb.
		p.rest(key.node, pullMemo)
		xlog.Debug("prompt cache cluster copy: the node does not serve pulls", "node", key.node, "error", err)
	case err != nil:
		p.rest(key.node, pullNodeRest)
		p.askAgainAt(key, time.Time{})
		xlog.Warn("prompt cache cluster copy: a pull request failed", "node", key.node, "error", err)
	default:
		if reply.Outcome == pullRefused || reply.Outcome == pullError {
			p.askAgainAt(key, p.now().Add(pullRetry))
		}
		xlog.Debug("prompt cache cluster copy: pull", "node", key.node, "outcome", reply.Outcome, "reason", reply.Reason, "files", reply.Files, "bytes", reply.Bytes)
	}
}

func (p *Puller) count(ctx context.Context, node string, reply *workerctl.PromptCachePullReply, err error) {
	if err != nil && isNoRoute(err) {
		return // no pull was asked of anyone
	}
	outcome := pullError
	if err == nil {
		outcome = reply.Outcome
	}
	if p.NodeName != nil {
		node = p.NodeName(node)
	}
	recordPull(ctx, node, outcome)
}

func (p *Puller) rests(nodeID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now().Before(p.resting[nodeID])
}

func (p *Puller) rest(nodeID string, d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	dropExpired(p.resting, now)
	p.resting[nodeID] = now.Add(d)
}

// claim takes the pull of key for this request, and reports false when the
// node was asked for it already.
func (p *Puller) claim(key pullKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if now.Before(p.asked[key]) {
		return false
	}
	if len(p.asked) >= maxPullMemo {
		dropExpired(p.asked, now)
	}
	for k := range p.asked {
		if len(p.asked) < maxPullMemo {
			break
		}
		// Any key: a lost one costs one verb.
		delete(p.asked, k)
	}
	p.asked[key] = now.Add(pullMemo)
	return true
}

// askAgainAt moves the end of the memo of key; the zero time drops it.
func (p *Puller) askAgainAt(key pullKey, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at.IsZero() {
		delete(p.asked, key)
		return
	}
	p.asked[key] = at
}

func dropExpired[K comparable](m map[K]time.Time, now time.Time) {
	for k, until := range m {
		if !now.Before(until) {
			delete(m, k)
		}
	}
}
