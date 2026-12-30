package agent

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// item is an entry that waits for its upload. Only the holder of the uploading
// token touches nTokens, sha and info; the rest is under Agent.mu.
type item struct {
	key     pc.Key
	size    int64
	lastUse time.Time
	fails   int
	// retryAt holds this entry alone, while the store is busy with it.
	retryAt time.Time

	nTokens int64 // 0 until read
	// sha is the hash of the file info describes, kept for a retry.
	sha  string
	info os.FileInfo
}

// errGone means the file of an entry was deleted or replaced meanwhile. The
// backend and the janitor do that at any time, so it is not a failure.
var errGone = errors.New("the entry changed")

var errNotReady = errors.New("the node cannot upload now")

func (a *Agent) path(k pc.Key) string { return filepath.Join(a.root, k.Backend, k.ModelDir, k.Name) }

func (a *Agent) header(k pc.Key) (pc.Header, error) {
	f, err := os.Open(a.path(k))
	if err != nil {
		return pc.Header{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return pc.Header{}, err
	}
	return pc.ReadHeader(bufio.NewReaderSize(f, 64<<10), info.Size())
}

// sameGroup reports whether one entry can replace the other: same model
// directory, compat id and namespace.
func sameGroup(x, y pc.Key) bool {
	nx, _, okx := pc.ParseEntry(x)
	ny, _, oky := pc.ParseEntry(y)
	return okx && oky && x.Backend == y.Backend && x.ModelDir == y.ModelDir && nx.Compat16 == ny.Compat16 && nx.NSID == ny.NSID
}

// uploadRate is the limit in force, in Mbit/s; 0 is none.
func (a *Agent) uploadRate() int {
	limit := 0
	if c := a.cluster(); c != nil {
		limit = max(c.UploadMbps, 0)
	}
	if relayed, _ := a.link(); relayed && (limit == 0 || limit > relayedMbps) {
		limit = relayedMbps
	}
	return limit
}

// ready reports whether the worker may upload at all: every purge of before
// its start must be applied first, or a purged entry could come back.
func (a *Agent) ready() bool {
	if a.cluster() == nil {
		return false
	}
	if _, synced := a.purged(); !synced {
		return false
	}
	if _, limited := a.link(); limited {
		return false
	}
	id, _ := a.node()
	return id != ""
}

// stepUpload uploads one entry if it can, and says how long to wait before the
// next call.
func (a *Agent) stepUpload(ctx context.Context) time.Duration {
	if !a.ready() {
		return settingsPoll
	}
	through, _ := a.purged()
	now := a.clock.now()
	a.mu.Lock()
	wait := a.retryAt.Sub(now)
	if a.pendingAt >= 0 && a.pendingAt != through {
		wait = 0
	}
	a.mu.Unlock()
	if wait > 0 {
		return min(wait, settingsPoll)
	}
	if did, err := a.uploadOne(ctx); !did || err != nil {
		return settingsPoll
	}
	return 0
}

// Flush uploads what the backends wrote last, before the worker exits. It ends
// with ctx and gives the number of entries left.
func (a *Agent) Flush(ctx context.Context) (left int, err error) {
	if a.cluster() == nil {
		return 0, nil
	}
	if err := a.scan(ctx); err != nil {
		return a.left(), err
	}
	for {
		if n := a.left(); n == 0 {
			select {
			case <-a.wakeScan: // an entry was replaced, or one appeared
				if err := a.scan(ctx); err != nil {
					return a.left(), err
				}
				continue
			default:
				return 0, nil
			}
		} else if !a.ready() {
			return n, errNotReady
		}
		did, err := a.uploadOne(ctx)
		if errors.Is(err, workerregistry.ErrPromptCachePurgesPending) {
			return a.left(), err // no sync comes in time
		}
		if err != nil || !did { // or every entry left waits for its retryAt
			_ = a.clock.sleep(ctx, time.Second)
		}
		if ctx.Err() != nil {
			return a.left(), cmp.Or(err, ctx.Err())
		}
	}
}

func (a *Agent) left() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.waiting)
}

// uploadOne uploads the next entry. did is false when none can go now. The error is
// one worth a retry; it is already noted.
func (a *Agent) uploadOne(ctx context.Context) (did bool, err error) {
	select {
	case a.uploading <- struct{}{}:
		defer func() { <-a.uploading }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	it, last := a.next()
	if it == nil {
		return false, nil
	}
	uctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	a.mu.Lock()
	if a.waiting[it.key] != it { // a purge or a scan took it
		a.mu.Unlock()
		return true, nil
	}
	a.current = &running{it.key, last, cancel}
	a.mu.Unlock()

	sent, h, err := a.upload(uctx, it)
	if err == nil {
		a.dropSuperseded(it.key, h)
	}
	through, _ := a.purged()

	a.mu.Lock()
	defer a.mu.Unlock()
	a.current = nil
	now := a.clock.now()
	finish := func() {
		if a.waiting[it.key] == it {
			delete(a.waiting, it.key)
		}
		a.done[it.key] = doneEntry{size: it.size, at: now}
	}
	forget := func() {
		if a.waiting[it.key] == it {
			delete(a.waiting, it.key)
		}
		wake(a.wakeScan)
	}
	switch {
	case err == nil:
		finish()
		if sent {
			a.counters.Uploaded++
			a.counters.UploadedBytes += it.size
		}
	case ctx.Err() != nil:
		return true, ctx.Err()
	case errors.Is(context.Cause(uctx), errPurged):
		a.skip(skipPurged)
		forget()
		return true, nil
	case errors.Is(err, errGone):
		forget()
		return true, nil
	case errors.Is(err, pc.ErrBadFile):
		xlog.Debug("prompt cache cluster copy: skipping an unreadable entry", "name", it.key.Name, "error", err)
		finish()
	case errors.Is(err, workerregistry.ErrPromptCacheTooLarge):
		a.skip(skipTooLarge)
		finish()
	case errors.Is(err, workerregistry.ErrPromptCachePurged):
		a.skip(skipPurged)
		finish()
	case errors.Is(err, workerregistry.ErrPromptCacheNotRouted):
		// Common after the switch went on: the files of before it.
		xlog.Debug("prompt cache cluster copy: no request of the user of this entry came to this node lately; it stays local for now", "name", it.key.Name)
		wait := routeRetry
		if d := a.done[it.key]; !d.retryAt.IsZero() && !last.After(d.lastUse) {
			wait = min(2*d.wait, routeRetryMax)
		}
		finish()
		d := a.done[it.key]
		d.retryAt, d.wait, d.lastUse = now.Add(wait), wait, last
		a.done[it.key] = d
	case errors.Is(err, workerregistry.ErrPromptCacheBusy):
		it.retryAt = now.Add(busyRetry)
	case errors.Is(err, workerregistry.ErrPromptCachePurgesPending):
		a.pendingAt, a.retryAt = through, now.Add(pendingRetry)
		return true, err
	default:
		it.fails++
		a.backoff = min(max(a.backoff*2, backoffMin), backoffMax)
		a.retryAt, a.pendingAt = now.Add(a.backoff), -1
		if a.counters.LastError != err.Error() {
			xlog.Warn("prompt cache cluster copy: upload failed", "next_retry", a.backoff, "error", err)
		}
		a.counters.LastError, a.errAt = err.Error(), now
		return true, err
	}
	a.backoff, a.retryAt, a.pendingAt = 0, time.Time{}, -1
	return true, nil
}

// next picks the newest entry, after the ones that failed before, so one bad
// entry does not block the queue. When several entries of its group wait it
// gives the longest of them, which may make the others useless.
func (a *Agent) next() (*item, time.Time) {
	now := a.clock.now()
	a.mu.Lock()
	type snapshot struct {
		it    *item
		fails int
		last  time.Time
	}
	all := make([]snapshot, 0, len(a.waiting))
	for _, it := range a.waiting {
		if !now.Before(it.retryAt) {
			all = append(all, snapshot{it, it.fails, it.lastUse})
		}
	}
	a.mu.Unlock()
	if len(all) == 0 {
		return nil, time.Time{}
	}
	best := slices.MinFunc(all, func(x, y snapshot) int {
		return cmp.Or(cmp.Compare(x.fails, y.fails), y.last.Compare(x.last), cmp.Compare(x.it.key.Name, y.it.key.Name))
	})
	group := slices.DeleteFunc(all, func(s snapshot) bool { return s.fails > best.fails || !sameGroup(s.it.key, best.it.key) })
	if len(group) > 1 {
		for _, s := range group {
			a.count(s.it)
			if s.it.nTokens > best.it.nTokens {
				best = s
			}
		}
	}
	return best.it, best.last
}

// count reads the token count of a waiting entry once.
func (a *Agent) count(it *item) {
	if it.nTokens == 0 {
		if h, err := a.header(it.key); err == nil {
			it.nTokens = h.NTokens
		}
	}
}

// dropSuperseded takes the waiting entries out that the stored entry extends.
func (a *Agent) dropSuperseded(stored pc.Key, h pc.Header) {
	a.mu.Lock()
	var group []*item
	for k, it := range a.waiting {
		if k != stored && sameGroup(k, stored) {
			group = append(group, it)
		}
	}
	a.mu.Unlock()
	for _, it := range group {
		a.count(it)
		if !h.Extends(it.key, it.nTokens) {
			continue
		}
		a.mu.Lock()
		if a.waiting[it.key] == it {
			delete(a.waiting, it.key)
			a.done[it.key] = doneEntry{size: it.size, at: a.clock.now()}
			a.skip(skipSuperseded)
		}
		a.mu.Unlock()
	}
}

// upload copies one entry to the store. sent is false when the store had it.
func (a *Agent) upload(ctx context.Context, it *item) (sent bool, h pc.Header, err error) {
	f, err := os.Open(a.path(it.key))
	if err != nil {
		return false, h, goneOr(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, h, err
	}
	// The open file stays whole when the backend renames another over it, so
	// what is sent is always one entry. Whether it is still the entry decides
	// if it is committed.
	current := func() (os.FileInfo, error) {
		now, err := os.Stat(a.path(it.key))
		if err != nil {
			return nil, goneOr(err)
		}
		if !os.SameFile(now, info) || now.Size() != info.Size() {
			return nil, errGone
		}
		return now, nil
	}
	if info.Size() != it.size {
		return false, h, errGone
	}
	if h, err = pc.ReadHeader(bufio.NewReaderSize(f, 64<<10), info.Size()); err != nil {
		return false, h, err
	}
	it.nTokens = h.NTokens
	node, incarnation := a.node()
	ask := func(sha string) (t workerctl.PromptCacheTicketReply, err error) {
		now, err := current()
		if err != nil {
			return t, err
		}
		return a.remote.PromptCacheTicket(ctx, node, workerctl.PromptCacheTicketRequest{
			Incarnation: incarnation,
			Entry: workerctl.PromptCacheEntryRef{
				Backend: it.key.Backend, ModelDir: it.key.ModelDir, Name: it.key.Name,
				Size: info.Size(), NTokens: h.NTokens, SHA256: sha,
				AgeMs: ageMs(a.clock.now(), now.ModTime()), PrefillTPS: a.prefillTPS(it.key),
			},
		})
	}
	if it.sha == "" || !os.SameFile(it.info, info) || !it.info.ModTime().Equal(info.ModTime()) {
		// The hash reads the whole file, which can be gigabytes. Ask first
		// whether the store takes the entry at all.
		if t, err := ask(""); err != nil || t.Have {
			return false, h, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return false, h, err
		}
		sum := sha256.New()
		if n, err := io.Copy(sum, &transferReader{ctx: ctx, r: f}); err != nil {
			return false, h, err
		} else if n != info.Size() {
			return false, h, errGone
		}
		it.sha, it.info = hex.EncodeToString(sum.Sum(nil)), info
	}

	ticket, err := ask(it.sha)
	if err != nil {
		return false, h, err
	}
	if ticket.Have {
		return false, h, nil
	}
	if _, err := current(); err != nil {
		return false, h, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, h, err
	}
	sctx, touch, stop := guardStall(ctx)
	defer stop()
	body := &transferReader{
		ctx: sctx, r: io.LimitReader(f, info.Size()), lim: &a.up, mbps: a.uploadRate,
		moved: func(int) { touch() },
	}
	uerr := a.remote.PromptCacheUpload(sctx, node, ticket, body, info.Size())
	if _, err := current(); err != nil {
		return false, h, err
	}
	if uerr != nil {
		if errors.Is(context.Cause(sctx), errStalled) {
			uerr = fmt.Errorf("prompt cache upload: %w", errStalled)
		}
		return false, h, uerr
	}
	var supersedes []string
	for _, o := range ticket.Older {
		older := pc.Key{Backend: it.key.Backend, ModelDir: it.key.ModelDir, Name: o.Name}
		if sameGroup(older, it.key) && h.Extends(older, o.NTokens) {
			supersedes = append(supersedes, o.Name)
		}
	}
	return true, h, a.remote.PromptCacheCommit(ctx, node, ticket.ID, supersedes)
}

func goneOr(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errGone
	}
	return err
}

// prefillTPS is the prompt speed the backend measured for the model, or 0.
func (a *Agent) prefillTPS(k pc.Key) float64 {
	k.Name = pc.SpeedName
	r, err := a.store.Get(context.Background(), k)
	if err != nil {
		return 0
	}
	defer func() { _ = r.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(r, 256))
	fields := strings.Fields(string(raw))
	if len(fields) < 2 || fields[0] != "prefill_tps" {
		return 0
	}
	v, err := strconv.ParseFloat(fields[1], 64)
	if err != nil || !(v > 0 && v < 1e9) { // also refuses NaN, which JSON cannot carry
		return 0
	}
	return v
}
