// Package agent is the worker half of the cluster copy of the disk prompt
// cache. The backend reads and writes its local files only. The agent copies
// the finished ones to the central store, and fetches the entries a frontend
// names in promptcache.pull into the local root, where the backend finds them.
//
// The files are the state: what waits for an upload is found again by a scan,
// so nothing is stored and a restart loses nothing. The counters and the
// queue are of this worker process, which alone owns its files.
package agent

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

const (
	// scanInterval is the time between two full scans. The watcher only
	// makes a scan early.
	scanInterval = time.Minute
	// settingsPoll is how soon a change of the settings, the link or the
	// purges is seen.
	settingsPoll = 5 * time.Second
	// maxWaiting bounds the upload queue. A later scan finds the rest.
	maxWaiting = 256
	// maxLastUse bounds the last uses in one report.
	maxLastUse = 2000
	// missAfter is when an unused pulled file counts as a miss.
	missAfter = 10 * time.Minute

	backoffMin = 5 * time.Second
	backoffMax = 5 * time.Minute
	// pendingRetry is the wait after a refusal for pending purges, when no
	// purge arrives before: a sync of the settings alone also ends it.
	pendingRetry = 30 * time.Second
	// routeRetry is the wait after a refusal because no request of the user of
	// the entry came to this node.
	routeRetry = 10 * time.Minute
	// routeRetryMax ends the growth of that wait. A frontend remembers a
	// request for 24 hours, so an entry that waits this long still finds it.
	routeRetryMax = 4 * time.Hour
	// busyRetry is the wait for one entry that the store does not take now.
	busyRetry = time.Minute
	// usesInterval is the time between two reports of the last uses.
	usesInterval = 5 * time.Minute
	// usesMargin is how far a report goes back before the one it follows.
	usesMargin = time.Hour
	// purgeMemory is how long a purge also refuses the entries of a pull
	// that a frontend asked for with a list it read before the purge.
	purgeMemory = 10 * time.Minute
)

// The reasons in PromptCacheClusterUsage.Skipped.
const (
	skipTooLarge   = "too_large"
	skipSuperseded = "superseded"
	skipOptOut     = "opt_out"
	skipPurged     = "purged"
)

var errPurged = errors.New("purged during the transfer")

// Remote is the central store as a worker reaches it.
type Remote interface {
	PromptCacheTicket(ctx context.Context, nodeID string, r workerctl.PromptCacheTicketRequest) (workerctl.PromptCacheTicketReply, error)
	PromptCacheUpload(ctx context.Context, nodeID string, t workerctl.PromptCacheTicketReply, body io.Reader, size int64) error
	PromptCacheCommit(ctx context.Context, nodeID string, id int64, supersedes []string) error
	PromptCacheUses(ctx context.Context, nodeID string, entries []workerctl.PromptCacheEntryRef) error
	PromptCacheDownload(ctx context.Context, url string) (io.ReadCloser, error)
}

var _ Remote = (*workerregistry.RegistrationClient)(nil)

// LinkInfo describes the path to the frontend: over a relay, and over one
// with a data limit.
type LinkInfo func() (relayed, dataLimited bool)

// Option configures an Agent.
type Option func(*Agent)

// WithNode gives the id of this node and the incarnation of its process. An
// empty id, before the registration, holds the uploads.
func WithNode(fn func() (nodeID, incarnation string)) Option {
	return func(a *Agent) { a.node = fn }
}

// WithState gives the state of the local disk tier. Pulls are refused in any
// state but on. Without it the tier counts as on.
func WithState(fn func() pc.State) Option {
	return func(a *Agent) { a.state = fn }
}

// WithGate lets a request wait for a pull. Without it every pull runs in the
// background.
func WithGate(g Gate) Option { return func(a *Agent) { a.gate = &g } }

// WithClock replaces the clock, for tests.
func WithClock(now func() time.Time, sleep func(ctx context.Context, d time.Duration) error) Option {
	return func(a *Agent) { a.clock = clock{now, sleep} }
}

// Agent copies cache entries between this worker and the central store.
type Agent struct {
	root     string
	store    *pc.DiskStore
	remote   Remote
	settings func() workerctl.PromptCacheSettings
	purged   func() (through int64, synced bool)
	link     LinkInfo
	node     func() (nodeID, incarnation string)
	state    func() pc.State
	gate     *Gate
	clock    clock

	up, down limiter
	// uploading holds one token: Run and Flush never upload at once.
	uploading chan struct{}
	// scanning runs one scan at a time.
	scanning sync.Mutex
	// slots bounds the downloads of all pulls together.
	slots   chan struct{}
	probing sync.Mutex

	// base ends the pulls when Run ends.
	base    context.Context
	endBase context.CancelFunc

	wakeScan, wakeUpload chan struct{}

	mu      sync.Mutex
	waiting map[pc.Key]*item
	// done are the entries that need no upload.
	done map[pc.Key]doneEntry
	// optedOut are the entries counted as skipped by an opt-out.
	optedOut map[pc.Key]bool
	current  *running
	pulls    map[pc.Key]*download
	pulled   map[pc.Key]pulledEntry
	purges   []recentPurge
	lastUse  []pc.Entry // of the last scan, newest first
	// usesAt is when the last uses were sent, usesOK when that worked last.
	usesAt, usesOK time.Time
	counters       workerctl.PromptCacheClusterUsage
	errAt          time.Time
	backoff        time.Duration
	retryAt        time.Time
	// pendingAt is the purge sequence at a refusal for pending purges, or -1.
	pendingAt int64
}

type doneEntry struct {
	size int64
	at   time.Time
	// retryAt, when set, is when to ask again for an entry that was refused
	// because no request of its user came to this node. A use of the file after
	// lastUse asks earlier. wait is the length of this wait; the next one is
	// longer.
	retryAt, lastUse time.Time
	wait             time.Duration
}

type running struct {
	key    pc.Key
	last   time.Time
	cancel context.CancelCauseFunc
}

type pulledEntry struct {
	mtime, at time.Time
	nTokens   int64
}

type recentPurge struct {
	scope promptcachesvc.Scope
	at    time.Time
}

// New returns the agent of the cache under root. purged gives the highest
// purge of the cluster this worker is known to have applied, also when a
// former process applied it, and whether the frontends have synced this
// process yet.
func New(root string, remote Remote, settings func() workerctl.PromptCacheSettings, purged func() (through int64, synced bool), link LinkInfo, opts ...Option) *Agent {
	a := &Agent{
		root: root, store: pc.NewDiskStore(root), remote: remote, settings: settings, purged: purged, link: link,
		clock:      clock{time.Now, realSleep},
		uploading:  make(chan struct{}, 1),
		slots:      make(chan struct{}, 4),
		wakeScan:   make(chan struct{}, 1),
		wakeUpload: make(chan struct{}, 1),
		waiting:    map[pc.Key]*item{},
		done:       map[pc.Key]doneEntry{},
		optedOut:   map[pc.Key]bool{},
		pulls:      map[pc.Key]*download{},
		pulled:     map[pc.Key]pulledEntry{},
		pendingAt:  -1,
	}
	for _, o := range opts {
		o(a)
	}
	if a.link == nil {
		a.link = func() (bool, bool) { return false, false }
	}
	if a.node == nil {
		a.node = func() (string, string) { return "", "" }
	}
	a.up.clock, a.down.clock = a.clock, a.clock
	a.base, a.endBase = context.WithCancel(context.Background())
	return a
}

// cluster is the settings block of the cluster copy, nil when it is off.
func (a *Agent) cluster() *workerctl.PromptCacheCluster {
	s := a.settings()
	if s.Disabled || a.root == "" {
		return nil
	}
	return s.Cluster
}

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Run watches the root and uploads until ctx ends. It returns when no
// transfer of it runs any more. Flush still works after it.
func (a *Agent) Run(ctx context.Context) {
	defer a.endBase()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { a.scanLoop(ctx) })
	wg.Go(func() {
		for ctx.Err() == nil {
			pause(ctx, a.wakeUpload, a.stepUpload(ctx))
		}
	})
}

func pause(ctx context.Context, wake <-chan struct{}, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
	case <-t.C:
	}
}

// OnPurge ends the transfers a purge covers. It returns when their pulls have
// stopped, so the caller deletes the files after the last one could land.
func (a *Agent) OnPurge(s promptcachesvc.Scope) {
	now := a.clock.now()
	var stopped []*download
	a.mu.Lock()
	a.purges = append(slices.DeleteFunc(a.purges, func(p recentPurge) bool { return now.Sub(p.at) > purgeMemory }), recentPurge{s, now})
	for k, d := range a.pulls {
		if covers(s, k, d.lastUse) {
			d.cancel(errPurged)
			stopped = append(stopped, d)
		}
	}
	if c := a.current; c != nil && covers(s, c.key, c.last) {
		c.cancel(errPurged)
	}
	for k, it := range a.waiting {
		if covers(s, k, it.lastUse) {
			delete(a.waiting, k)
		}
	}
	a.mu.Unlock()
	for _, d := range stopped {
		<-d.done
	}
	wake(a.wakeScan)
}

// covers reports whether the purge deletes the entry.
func covers(s promptcachesvc.Scope, k pc.Key, lastUse time.Time) bool {
	name, model16, ok := pc.ParseEntry(k)
	if !ok {
		return false
	}
	if slices.Contains(s.NSIDs, name.NSID) {
		return true
	}
	if !s.All && (s.Model16 == "" || s.Model16 != model16) {
		return false
	}
	return s.Before.IsZero() || !lastUse.After(s.Before)
}

// purgedLately reports whether a purge of the last minutes covers an entry
// last used at lastUse. A namespace purge is no ban: a later use counts.
func (a *Agent) purgedLately(k pc.Key, lastUse time.Time) bool {
	now := a.clock.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.ContainsFunc(a.purges, func(p recentPurge) bool {
		return now.Sub(p.at) <= purgeMemory && !lastUse.After(p.at) && covers(p.scope, k, lastUse)
	})
}

// skip counts an entry that is not uploaded. Call it with mu held.
func (a *Agent) skip(reason string) {
	if a.counters.Skipped == nil {
		a.counters.Skipped = map[string]int64{}
	}
	a.counters.Skipped[reason]++
}

// Usage reports the counters since the start of the process and the queue. It
// names no entry: a name holds a hash of the prompt, and every worker may read
// the replies on the message bus.
func (a *Agent) Usage() workerctl.PromptCacheClusterUsage {
	now := a.clock.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	u := a.counters
	if u.Skipped != nil {
		u.Skipped = make(map[string]int64, len(a.counters.Skipped))
		for k, v := range a.counters.Skipped {
			u.Skipped[k] = v
		}
	}
	for _, it := range a.waiting {
		u.BacklogFiles++
		u.BacklogBytes += it.size
	}
	if u.LastError != "" {
		u.LastErrorAgeMs = ageMs(now, a.errAt)
	}
	return u
}

// sendUses tells the store when the entries were last used, so it knows which
// ones are still of use.
func (a *Agent) sendUses(ctx context.Context) {
	node, _ := a.node()
	now := a.clock.now()
	a.mu.Lock()
	if node == "" || now.Sub(a.usesAt) < usesInterval {
		a.mu.Unlock()
		return
	}
	var uses []workerctl.PromptCacheEntryRef
	for _, e := range a.lastUse {
		// The margin covers a use during the upload of its entry, which the
		// store did not know yet.
		if e.LastUse.Before(a.usesOK.Add(-usesMargin)) {
			break // newest first
		}
		uses = append(uses, workerctl.PromptCacheEntryRef{
			Backend: e.Backend, ModelDir: e.ModelDir, Name: e.Name, AgeMs: ageMs(now, e.LastUse),
		})
	}
	a.usesAt = now
	a.mu.Unlock()
	if len(uses) > 0 {
		if err := a.remote.PromptCacheUses(ctx, node, uses); err != nil {
			xlog.Debug("prompt cache cluster copy: could not report the last uses", "error", err)
			return
		}
	}
	a.mu.Lock()
	a.usesOK = now
	a.mu.Unlock()
}

func ageMs(now, at time.Time) int64 { return max(now.Sub(at).Milliseconds(), 0) }

func newestFirst(x, y pc.Entry) int {
	return cmp.Or(y.LastUse.Compare(x.LastUse), cmp.Compare(x.Name, y.Name))
}
