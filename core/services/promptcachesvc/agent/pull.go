package agent

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

const (
	maxPullEntries = 16
	maxPullFiles   = 3
	maxPullBytes   = int64(2) << 30
	// maxPulls bounds the pulls that wait or run on this worker.
	maxPulls = 64
	// probeBytes and probeTime bound the first measure of the link.
	probeBytes = 8 << 20
	probeTime  = 3 * time.Second
	// minObserved is the smallest transfer that tells a speed.
	minObserved = 1 << 20
	waitPoll    = 50 * time.Millisecond
)

// The outcomes of a pull.
const (
	outcomePulled     = "pulled"
	outcomeBackground = "background"
	outcomeHave       = "have"
	outcomeNoMatch    = "no_match"
	outcomeRefused    = "refused"
	outcomeError      = "error"
)

// Gate decides whether a request waits for a pull. The types here have the
// fields of the types of package gate, so a conversion adapts one to the other.
type Gate struct {
	Decide  func(GateInput) GatePlan
	Overrun func(elapsed time.Duration, done, total int64, recompute time.Duration) bool
	Link    LinkMeter
}

// GateInput is what the decision needs.
type GateInput struct {
	Entries      []workerctl.PromptCacheEntryRef // that fit this node, newest first
	PromptTokens int64
	LocalTPS     float64 // 0 = not measured
	LinkBps      float64 // 0 = not measured
	MaxWait      time.Duration
}

// GatePlan says which entries to take and how long the request may wait; 0 is
// not at all.
type GatePlan struct {
	Take    []int
	Wait    time.Duration
	Outcome string
}

// LinkMeter remembers the speed of the link to the store.
type LinkMeter interface {
	Observe(bytes int64, d time.Duration)
	Bps() float64
}

// download is one entry on its way into the cache directory.
type download struct {
	ref     workerctl.PromptCacheEntryRef
	key     pc.Key
	lastUse time.Time
	ctx     context.Context
	cancel  context.CancelCauseFunc
	moved   atomic.Int64
	done    chan struct{}
	err     error // valid after done
}

func refused(reason string) workerctl.PromptCachePullReply {
	return workerctl.PromptCachePullReply{Outcome: outcomeRefused, Reason: reason}
}

// Pull serves promptcache.pull. It returns within r.MaxWaitMs, and the
// transfers it started go on after it.
func (a *Agent) Pull(ctx context.Context, r workerctl.PromptCachePullRequest) workerctl.PromptCachePullReply {
	arrived, start := a.clock.now(), time.Now()
	maxWait := time.Duration(max(r.MaxWaitMs, 0)) * time.Millisecond
	left := func() time.Duration { return maxWait - time.Since(start) }

	if a.cluster() == nil {
		return refused("off")
	}
	if a.base.Err() != nil {
		return refused("stopping")
	}
	if _, limited := a.link(); limited {
		return refused("metered_link")
	}
	if through, synced := a.purged(); !synced || r.PurgeSeq > through {
		return refused("purges_pending")
	}
	if a.state != nil {
		if s := a.state(); s != pc.StateOn {
			return refused(string(cmp.Or(s, pc.StateUnknown)))
		}
	}

	refs, reason := a.fitting(ctx, r, left)
	if len(refs) == 0 {
		return workerctl.PromptCachePullReply{Outcome: outcomeNoMatch, Reason: reason}
	}
	refs = slices.DeleteFunc(refs, func(e workerctl.PromptCacheEntryRef) bool {
		return a.purgedLately(keyOf(e), arrived.Add(-age(e)))
	})
	if len(refs) == 0 {
		return refused("purged")
	}
	refs = slices.DeleteFunc(refs, func(e workerctl.PromptCacheEntryRef) bool {
		_, err := os.Stat(a.path(keyOf(e)))
		return err == nil
	})
	if len(refs) == 0 {
		return workerctl.PromptCachePullReply{Outcome: outcomeHave}
	}

	var plan GatePlan
	tps := a.prefillTPS(keyOf(refs[0]))
	if a.gate != nil {
		if r.PromptTokens > 0 && maxWait > 0 && a.gate.Link.Bps() <= 0 {
			a.probe(ctx, refs[0], min(probeTime, left()))
		}
		plan = a.gate.Decide(GateInput{
			Entries: refs, PromptTokens: r.PromptTokens, LocalTPS: tps, LinkBps: a.gate.Link.Bps(), MaxWait: max(left(), 0),
		})
		if len(plan.Take) == 0 {
			return workerctl.PromptCachePullReply{Outcome: cmp.Or(plan.Outcome, outcomeNoMatch)}
		}
	} else {
		for i := range refs {
			plan.Take = append(plan.Take, i)
		}
	}
	taken := make([]workerctl.PromptCacheEntryRef, 0, len(plan.Take))
	for _, i := range plan.Take {
		taken = append(taken, refs[i])
	}
	downloads, ok := a.start(taken, arrived)
	if !ok {
		return refused("busy")
	}
	wait := min(plan.Wait, left())
	if wait <= 0 || r.PromptTokens <= 0 {
		return workerctl.PromptCachePullReply{Outcome: outcomeBackground}
	}
	if reason := a.await(ctx, downloads, wait, recompute(taken, r.PromptTokens, tps)); reason != "" {
		return workerctl.PromptCachePullReply{Outcome: outcomeBackground, Reason: reason}
	}
	reply := workerctl.PromptCachePullReply{Outcome: outcomePulled}
	for _, d := range downloads {
		if d.err != nil {
			reply.Reason = cmp.Or(reply.Reason, d.err.Error())
			continue
		}
		reply.Files++
		reply.Bytes += d.ref.Size
	}
	if reply.Files == 0 {
		reply.Outcome = outcomeError
	}
	return reply
}

// recompute is the time to compute again what the entries would save. The
// first one is the newest, and most likely the prompt that waits.
func recompute(taken []workerctl.PromptCacheEntryRef, promptTokens int64, localTPS float64) time.Duration {
	tps := cmp.Or(localTPS, taken[0].PrefillTPS)
	if tps <= 0 {
		return 0
	}
	return time.Duration(float64(min(promptTokens, taken[0].NTokens)) / tps * float64(time.Second))
}

// await waits for the downloads and gives the reason when it stops before
// their end.
func (a *Agent) await(ctx context.Context, downloads []*download, wait, again time.Duration) string {
	start := time.Now()
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	poll := time.NewTicker(waitPoll)
	defer poll.Stop()
	var total int64
	for _, d := range downloads {
		total += d.ref.Size
	}
	for _, d := range downloads {
		for open := true; open; {
			select {
			case <-d.done:
				open = false
			case <-ctx.Done():
				return "cancelled"
			case <-timeout.C:
				return "timeout"
			case <-poll.C:
				var moved int64
				for _, d := range downloads {
					moved += d.moved.Load()
				}
				if again > 0 && moved > 0 && a.gate.Overrun(time.Since(start), moved, total, again) {
					return "overrun"
				}
			}
		}
	}
	return ""
}

func keyOf(e workerctl.PromptCacheEntryRef) pc.Key {
	return pc.Key{Backend: e.Backend, ModelDir: e.ModelDir, Name: e.Name}
}

func age(e workerctl.PromptCacheEntryRef) time.Duration {
	return time.Duration(max(e.AgeMs, 0)) * time.Millisecond
}

// fitting gives the newest entries the backend of this node can restore, at
// most maxPullFiles and maxPullBytes. A model that loads now has no manifest
// yet, so it waits for one as long as the request may.
func (a *Agent) fitting(ctx context.Context, r workerctl.PromptCachePullRequest, left func() time.Duration) ([]workerctl.PromptCacheEntryRef, string) {
	refs := slices.Clone(r.Entries[:min(len(r.Entries), maxPullEntries)])
	refs = slices.DeleteFunc(refs, func(e workerctl.PromptCacheEntryRef) bool {
		_, _, ok := pc.ParseEntry(keyOf(e))
		sum, err := hex.DecodeString(e.SHA256)
		return !ok || e.Size <= 0 || err != nil || len(sum) != sha256.Size
	})
	if len(refs) == 0 {
		return nil, "no_entry"
	}
	slices.SortStableFunc(refs, func(x, y workerctl.PromptCacheEntryRef) int { return cmp.Compare(age(x), age(y)) })

	var local map[string]localModel
	for {
		if local = a.localModels(ctx, refs); len(local) > 0 {
			break
		}
		if d := min(left(), waitPoll); d <= 0 || realSleep(ctx, d) != nil {
			return nil, "no_manifest"
		}
	}
	reason := "other_state"
	var out []workerctl.PromptCacheEntryRef
	var total int64
	for _, e := range refs {
		name, model16, _ := pc.ParseEntry(keyOf(e))
		m, ok := local[e.Backend+"/"+model16]
		if !ok || m.dir != e.ModelDir || m.compat != name.Compat16 {
			continue
		}
		if e.Size > maxPullBytes-total {
			reason = skipTooLarge
			continue
		}
		total += e.Size
		if out = append(out, e); len(out) == maxPullFiles {
			break
		}
	}
	return out, reason
}

// localModel is how the backend of this node names the entries of a model.
type localModel struct {
	dir, compat string
	written     time.Time
}

// localModels reads the manifests of the models of refs. A backend writes the
// manifest at each load, so after an upgrade the newest one counts and the
// directory of the old build does not.
func (a *Agent) localModels(ctx context.Context, refs []workerctl.PromptCacheEntryRef) map[string]localModel {
	keys, err := a.store.Meta(ctx)
	if err != nil {
		return nil
	}
	out := map[string]localModel{}
	for _, k := range keys {
		if k.Name != pc.ManifestName || !slices.ContainsFunc(refs, func(e workerctl.PromptCacheEntryRef) bool {
			return e.Backend == k.Backend && e.ModelDir[17:] == k.ModelDir[17:]
		}) {
			continue
		}
		info, err := os.Stat(filepath.Join(a.root, k.Backend, k.ModelDir, k.Name))
		id := k.Backend + "/" + k.ModelDir[17:]
		if err != nil || !info.ModTime().After(out[id].written) {
			continue
		}
		var manifest struct {
			Compat string `json:"compat"`
		}
		r, err := a.store.Get(ctx, k)
		if err != nil {
			continue
		}
		err = json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&manifest)
		_ = r.Close()
		if err != nil || manifest.Compat == "" {
			continue
		}
		out[id] = localModel{dir: k.ModelDir, compat: manifest.Compat, written: info.ModTime()}
	}
	return out
}

// probe measures the link with the start of an entry the worker wants anyway,
// so the store needs no test object. One probe runs at a time.
func (a *Agent) probe(ctx context.Context, e workerctl.PromptCacheEntryRef, limit time.Duration) {
	if limit <= 0 || !a.probing.TryLock() {
		return
	}
	defer a.probing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	body, err := a.remote.PromptCacheDownload(ctx, e.URL)
	if err != nil {
		return
	}
	defer func() { _ = body.Close() }()
	n, _ := io.Copy(io.Discard, io.LimitReader(a.inbound(ctx, body, nil), probeBytes))
	if n >= min(minObserved, e.Size) {
		a.gate.Link.Observe(n, max(time.Since(start), time.Microsecond))
	}
}

// inbound limits a download on a relayed path.
func (a *Agent) inbound(ctx context.Context, r io.Reader, moved func(int)) *transferReader {
	return &transferReader{ctx: ctx, r: r, lim: &a.down, moved: moved, mbps: func() int {
		if relayed, _ := a.link(); relayed {
			return relayedMbps
		}
		return 0
	}}
}

// start begins the downloads of taken, in order, and joins the ones that run.
func (a *Agent) start(taken []workerctl.PromptCacheEntryRef, arrived time.Time) (all []*download, ok bool) {
	var own []*download
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pulls)+len(taken) > maxPulls {
		return nil, false
	}
	for _, e := range taken {
		k := keyOf(e)
		d := a.pulls[k]
		if d == nil {
			d = &download{ref: e, key: k, lastUse: arrived.Add(-age(e)), done: make(chan struct{})}
			// Not the context of the request: the next turn may need the entry
			// when this one is over.
			d.ctx, d.cancel = context.WithCancelCause(a.base)
			a.pulls[k] = d
			own = append(own, d)
		}
		all = append(all, d)
	}
	if len(own) > 0 {
		go func() {
			for _, d := range own {
				a.download(d)
			}
		}()
	}
	return all, true
}

func (a *Agent) download(d *download) {
	select {
	case a.slots <- struct{}{}:
		d.err = a.fetch(d)
		<-a.slots
	case <-d.ctx.Done():
		d.err = context.Cause(d.ctx)
	}
	a.mu.Lock()
	delete(a.pulls, d.key)
	if d.err != nil {
		delete(a.done, d.key)
		if !errors.Is(d.err, errPurged) && a.base.Err() == nil {
			a.counters.LastError, a.errAt = d.err.Error(), a.clock.now()
		}
	}
	a.mu.Unlock()
	d.cancel(nil)
	close(d.done)
}

func (a *Agent) fetch(d *download) error {
	if err := context.Cause(d.ctx); err != nil {
		return err
	}
	if a.purgedLately(d.key, d.lastUse) {
		return errPurged
	}
	if _, err := os.Stat(a.path(d.key)); err == nil {
		return nil // the backend wrote it meanwhile
	}
	ctx, touch, stop := guardStall(d.ctx)
	defer stop()
	start := time.Now()
	body, err := a.remote.PromptCacheDownload(ctx, d.ref.URL)
	if err != nil {
		return causeOr(ctx, err)
	}
	// A body that ignores the context must not hold a purge.
	unhook := context.AfterFunc(ctx, func() { _ = body.Close() })
	defer func() {
		unhook()
		_ = body.Close()
	}()
	verified := &verifyReader{
		r: a.inbound(ctx, body, func(n int) {
			touch()
			d.moved.Add(int64(n))
		}),
		left: d.ref.Size, want: d.ref.SHA256, sum: sha256.New(),
	}
	// The store has it: mark it before the file appears, so no scan queues it.
	a.mu.Lock()
	a.done[d.key] = doneEntry{size: d.ref.Size, at: a.clock.now()}
	a.mu.Unlock()
	if err := a.store.PutAt(ctx, d.key, verified, d.lastUse); err != nil {
		return causeOr(ctx, err)
	}
	if a.gate != nil && d.ref.Size >= minObserved {
		a.gate.Link.Observe(d.ref.Size, max(time.Since(start), time.Microsecond))
	}
	mtime := d.lastUse
	if info, err := os.Stat(a.path(d.key)); err == nil && info.ModTime().Before(mtime) {
		mtime = info.ModTime() // a filesystem with coarse times
	}
	a.mu.Lock()
	a.counters.Pulled++
	a.counters.PulledBytes += d.ref.Size
	a.pulled[d.key] = pulledEntry{mtime: mtime, at: a.clock.now(), nTokens: d.ref.NTokens}
	a.mu.Unlock()
	return nil
}

func causeOr(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

// verifyReader ends with an error instead of io.EOF when the bytes are not
// the ones the index promises, so the store never renames them into place.
type verifyReader struct {
	r    io.Reader
	left int64
	want string
	sum  hash.Hash
}

func (v *verifyReader) Read(p []byte) (int, error) {
	n, err := v.r.Read(p)
	v.sum.Write(p[:n])
	v.left -= int64(n)
	switch {
	case v.left < 0:
		return 0, errors.New("the stored entry is larger than its index says")
	case errors.Is(err, io.EOF) && v.left > 0:
		return 0, fmt.Errorf("the stored entry is %d bytes short", v.left)
	case errors.Is(err, io.EOF) && !strings.EqualFold(hex.EncodeToString(v.sum.Sum(nil)), v.want):
		return 0, errors.New("the stored entry does not match its hash")
	}
	return n, err
}
