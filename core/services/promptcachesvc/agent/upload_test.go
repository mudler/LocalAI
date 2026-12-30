package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

var _ = Describe("Uploading entries", func() {
	var r *rig
	bg := context.Background()
	BeforeEach(func() { r = newRig() })

	It("uploads a finished file once and nothing else", func() {
		tokens := seq(1, 64)
		name := r.entry(nsA, tokens, time.Minute)
		dir := filepath.Dir(r.file(name))
		for _, other := range []string{nameOf(nsA, seq(9, 9)) + ".tmp", ".put-" + name + "-1", pc.ManifestName, pc.LockName, "notes.txt"} {
			Expect(os.WriteFile(filepath.Join(dir, other), content(tokens, 0, 1), 0o600)).To(Succeed())
		}
		Expect(os.WriteFile(filepath.Join(dir, pc.SpeedName), []byte("prefill_tps 812.5\n"), 0o600)).To(Succeed())
		r.drain()
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(1))
		got := r.remote.tickets[0]
		Expect(got.Incarnation).To(Equal("i1"))
		want := content(tokens, 0, 100)
		Expect(got.Entry.Name).To(Equal(name))
		Expect(got.Entry.Size).To(Equal(int64(len(want))))
		Expect(got.Entry.NTokens).To(Equal(int64(64)))
		Expect(got.Entry.PrefillTPS).To(Equal(812.5))
		Expect(got.Entry.AgeMs).To(BeNumerically("~", 60_000, 1000))
		Expect(got.Entry.SHA256).To(Equal(r.central(nsB, tokens, 0).SHA256))
		Expect(r.remote.objects[name]).To(Equal(want))
		Expect(r.remote.committed()).To(ConsistOf(name))
		u := r.Usage()
		Expect(u.Uploaded).To(Equal(int64(1)))
		Expect(u.UploadedBytes).To(Equal(int64(len(want))))
		Expect(u.BacklogFiles).To(BeZero())
		Expect(u.LastError).To(BeEmpty())
		Expect(json.Marshal(u)).ToNot(ContainSubstring(name), "the usage goes over the message bus")
	})

	It("does not upload again when the backend touches a file, and does when it comes back after a delete", func() {
		name := r.entry(nsA, seq(1, 64), time.Hour)
		r.drain()
		now := r.clk.Now()
		Expect(os.Chtimes(r.file(name), now, now)).To(Succeed())
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(1))
		Expect(os.Remove(r.file(name))).To(Succeed())
		r.clk.Add(time.Second)
		r.drain()
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(2))
	})

	It("sends no bytes when the store has the entry", func() {
		r.remote.reply.Have = true
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		Expect(r.remote.objects).To(BeEmpty())
		Expect(r.Usage().Uploaded).To(BeZero())
		Expect(r.Usage().BacklogFiles).To(BeZero())
	})

	It("waits for the first sync and for the registration", func() {
		r.change(func() { r.synced = false })
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		Expect(r.remote.tickets).To(BeEmpty())
		Expect(r.Usage().BacklogFiles).To(Equal(1))
		r.change(func() { r.synced = true })
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(1))
	})

	It("does nothing while the cluster copy is off", func() {
		r.change(func() { r.set.Cluster = nil })
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		Expect(r.remote.tickets).To(BeEmpty())
		Expect(r.Flush(bg)).To(BeZero())
	})

	Context("with a longer entry that extends a shorter one", func() {
		It("uploads only the longer when both wait", func() {
			r.entry(nsA, seq(1, 64), 0) // the newest
			long := r.entry(nsA, seq(1, 128), time.Minute)
			other := r.entry(nsA, seq(500, 32), time.Minute)
			foreign := r.entry(nsB, seq(1, 32), time.Minute)
			r.drain()
			Expect(r.remote.committed()).To(ConsistOf(long, other, foreign))
			Expect(r.Usage().Skipped).To(HaveKeyWithValue("superseded", int64(1)))
		})

		It("names the shorter one that is central", func() {
			short, diverged := nameOf(nsA, seq(1, 64)), nameOf(nsA, seq(7, 64))
			foreign := nameOf(nsB, seq(1, 64))
			r.remote.reply.Older = []workerctl.PromptCacheOlder{{Name: short, NTokens: 64}, {Name: diverged, NTokens: 64}, {Name: foreign, NTokens: 64}, {Name: "junk", NTokens: 1}, {Name: short, NTokens: 9999}}
			long := r.entry(nsA, seq(1, 128), 0)
			r.drain()
			Expect(r.remote.commits[long]).To(Equal([]string{short}))
		})

		It("supersedes nothing when the longer one has media", func() {
			r.remote.reply.Older = []workerctl.PromptCacheOlder{{Name: nameOf(nsA, seq(1, 32)), NTokens: 32}}
			short := r.entry(nsA, seq(1, 64), time.Minute)
			long := nameOf(nsA, seq(1, 128))
			r.put(long, content(seq(1, 128), 1, 100), 0)
			r.drain()
			Expect(r.remote.committed()).To(ConsistOf(short, long))
			Expect(r.remote.commits[long]).To(BeEmpty())
		})
	})

	It("keeps the entries of an opted out model local, and counts each once", func() {
		r.change(func() { r.set.Cluster.OptOut = []string{model16} })
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		r.drain()
		Expect(r.remote.tickets).To(BeEmpty())
		Expect(r.Usage().Skipped).To(HaveKeyWithValue("opt_out", int64(1)))
		Expect(r.Usage().BacklogFiles).To(BeZero())
		r.change(func() { r.set.Cluster = &workerctl.PromptCacheCluster{} })
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(1))
	})

	DescribeTable("commits nothing of an entry that changes during the upload", func(change func(name string), want int) {
		name := r.entry(nsA, seq(1, 64), 0)
		once := true
		r.remote.onUpload = func(context.Context) {
			if once {
				once = false
				change(name)
			}
		}
		Expect(r.scan(bg)).To(Succeed())
		r.stepUpload(bg)
		Expect(r.remote.committed()).To(BeEmpty())
		Expect(r.Usage().LastError).To(BeEmpty())
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(want))
		if want > 0 {
			Expect(r.remote.objects[name]).To(HaveLen(len(content(seq(1, 64), 0, 100))))
		}
	},
		Entry("deleted", func(name string) { Expect(os.Remove(r.file(name))).To(Succeed()) }, 0),
		Entry("replaced", func(name string) { r.put(name, content(seq(1, 64), 0, 100), 0) }, 1),
	)

	It("backs off from a store that fails, and goes on when it is back", func() {
		r.remote.uploadErr = errors.New("store down")
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		for _, want := range []time.Duration{5, 10, 20, 40, 80, 160, 300, 300} {
			n := len(r.remote.tickets)
			r.clk.Add(want*time.Second - time.Millisecond)
			r.drain()
			Expect(r.remote.tickets).To(HaveLen(n), "before %ds", want)
			r.clk.Add(time.Millisecond)
			r.drain()
			Expect(r.remote.tickets).To(HaveLen(n+1), "after %ds", want)
		}
		r.clk.Add(7 * time.Second)
		u := r.Usage()
		Expect(u.LastError).To(Equal("store down"))
		Expect(u.LastErrorAgeMs).To(Equal(int64(7000)))
		Expect(u.BacklogFiles).To(Equal(1))
		r.remote.uploadErr = nil
		r.clk.Add(5 * time.Minute)
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(1))
	})

	It("keeps a bounded queue and finds the rest again", func() {
		r.remote.ticketErr = errors.New("store down")
		oldest := r.entry(nsA, seq(0, 16), time.Hour)
		for i := range int32(maxWaiting + 3) {
			r.entry(nsA, seq(1000*(i+1), 16), time.Minute)
		}
		r.drain()
		Expect(r.Usage().BacklogFiles).To(Equal(maxWaiting))
		Expect(r.waiting).ToNot(HaveKey(pc.Key{Backend: backend, ModelDir: modelDir, Name: oldest}))
		r.remote.ticketErr = nil
		r.clk.Add(time.Minute)
		r.drain()
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(maxWaiting + 4))
	})

	DescribeTable("takes a refusal of one entry as final", func(refusal error, reason string) {
		r.remote.ticketErr = refusal
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(1))
		Expect(r.Usage().Skipped).To(HaveKeyWithValue(reason, int64(1)))
		Expect(r.Usage().LastError).To(BeEmpty())
	},
		Entry("too large", workerregistry.ErrPromptCacheTooLarge, "too_large"),
		Entry("purged", workerregistry.ErrPromptCachePurged, "purged"),
	)

	It("sets an entry aside when no request of its user came to this node, and goes on with the others", func() {
		r.remote.refuse = map[string]error{}
		foreign := r.entry(nsB, seq(1, 64), time.Hour)
		r.remote.refuse[foreign] = workerregistry.ErrPromptCacheNotRouted
		mine := r.entry(nsA, seq(1, 64), 2*time.Hour)
		r.drain()
		r.drain()
		Expect(r.remote.committed()).To(ConsistOf(mine))
		Expect(r.remote.tickets).To(HaveLen(2))
		Expect(r.Usage().LastError).To(BeEmpty())
		Expect(r.Usage().BacklogFiles).To(BeZero())
		Expect(r.Flush(bg)).To(BeZero(), "a shutdown does not wait for it")
		Expect(r.remote.tickets).To(HaveLen(2))

		By("asking again when the entry is used, which takes a request")
		now := r.clk.Now()
		Expect(os.Chtimes(r.file(foreign), now, now)).To(Succeed())
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(3))
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(3))

		By("asking less and less often, for a request with another prompt of the user")
		n := len(r.remote.tickets)
		for _, wait := range []time.Duration{10, 20, 40, 80, 160, 240, 240} {
			r.clk.Add(wait*time.Minute - time.Second)
			r.drain()
			Expect(r.remote.tickets).To(HaveLen(n), "before %dm", wait)
			r.clk.Add(time.Second)
			r.drain()
			n++
			Expect(r.remote.tickets).To(HaveLen(n), "after %dm", wait)
		}
		for _, t := range r.remote.tickets {
			if t.Entry.Name == foreign {
				Expect(t.Entry.SHA256).To(BeEmpty(), "the file was read for a refusal")
			}
		}
		delete(r.remote.refuse, foreign)
		r.clk.Add(4 * time.Hour)
		r.drain()
		Expect(r.remote.committed()).To(ConsistOf(mine, foreign))
	})

	It("hashes nothing that the store has already", func() {
		r.remote.reply.Have = true
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		Expect(r.remote.questions).To(Equal(1))
		Expect(r.remote.tickets).To(BeEmpty())
		Expect(r.Usage().Uploaded).To(BeZero())
		Expect(r.Usage().BacklogFiles).To(BeZero())
	})

	It("goes on with the others when the store is busy with one entry", func() {
		held := r.entry(nsB, seq(1, 64), 0)
		r.remote.refuse = map[string]error{held: workerregistry.ErrPromptCacheBusy}
		mine := r.entry(nsA, seq(1, 64), time.Hour)
		r.drain()
		Expect(r.remote.committed()).To(ConsistOf(mine))
		Expect(r.Usage().LastError).To(BeEmpty())
		Expect(r.Usage().BacklogFiles).To(Equal(1), "it still waits")
		n := len(r.remote.tickets)
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(n))
		delete(r.remote.refuse, held)
		r.clk.Add(busyRetry)
		r.drain()
		Expect(r.remote.committed()).To(ConsistOf(mine, held))
	})

	It("waits for a busy entry in a flush, as long as the flush may take", func() {
		held := r.entry(nsB, seq(1, 64), 0)
		r.remote.refuse = map[string]error{held: workerregistry.ErrPromptCacheBusy}
		ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
		defer cancel()
		left, err := r.Flush(ctx)
		Expect(err).To(HaveOccurred())
		Expect(left).To(Equal(1))
	})

	It("tells the store which entries are in use, over its own connection to the frontend", func() {
		first := r.entry(nsA, seq(1, 64), 3*time.Hour)
		names := func() (out []string) {
			for _, u := range r.remote.uses[len(r.remote.uses)-1] {
				out = append(out, u.Name)
			}
			return out
		}
		Expect(r.scan(bg)).To(Succeed())
		r.remote.usesErr = errors.New("away")
		r.sendUses(bg)
		r.remote.usesErr = nil
		r.sendUses(bg)
		Expect(r.remote.uses).To(HaveLen(1), "a failure waits too")
		r.clk.Add(usesInterval)
		r.sendUses(bg)
		Expect(r.remote.uses).To(HaveLen(2))
		Expect(names()).To(ConsistOf(first))
		Expect(r.remote.uses[1][0].AgeMs).To(BeNumerically("~", (3*time.Hour + usesInterval).Milliseconds(), 1000))

		By("sending only what was used since")
		second := r.entry(nsB, seq(1, 64), 0)
		r.clk.Add(usesInterval)
		Expect(r.scan(bg)).To(Succeed())
		r.sendUses(bg)
		Expect(names()).To(ConsistOf(second))
	})

	It("waits for the next sync when purges are pending", func() {
		r.remote.ticketErr = workerregistry.ErrPromptCachePurgesPending
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		r.drain()
		Expect(r.remote.tickets).To(HaveLen(1))
		Expect(r.Usage().LastError).To(BeEmpty())
		r.remote.ticketErr = nil
		r.change(func() { r.through = 3 })
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(1))
	})

	DescribeTable("limits the rate", func(mbps int, relayed bool, want time.Duration) {
		r.change(func() { r.set.Cluster.UploadMbps, r.relayed = mbps, relayed })
		r.put(nameOf(nsA, seq(1, 64)), content(seq(1, 64), 0, 20_000_000), 0)
		start := r.clk.Now()
		r.drain()
		Expect(r.remote.committed()).To(HaveLen(1))
		Expect(r.clk.Now().Sub(start)).To(BeNumerically("~", want, want/5+time.Millisecond))
	},
		Entry("80 Mbit/s", 80, false, 2*time.Second),
		Entry("none", 0, false, time.Duration(0)),
		Entry("a relay without a setting", 0, true, 8*time.Second),
		Entry("a relay with a higher setting", 80, true, 8*time.Second),
		Entry("a relay with a lower setting", 10, true, 16*time.Second),
	)

	It("uploads nothing over a link with a data limit", func() {
		r.change(func() { r.relayed, r.metered = true, true })
		r.entry(nsA, seq(1, 64), 0)
		r.drain()
		Expect(r.remote.tickets).To(BeEmpty())
		left, err := r.Flush(bg)
		Expect(left).To(Equal(1))
		Expect(err).To(MatchError(errNotReady))
	})

	It("ends the upload that a purge covers", func() {
		r.entry(nsA, seq(1, 64), 0)
		started := make(chan struct{})
		r.remote.onUpload = func(ctx context.Context) { close(started); <-ctx.Done() }
		Expect(r.scan(bg)).To(Succeed())
		done := make(chan struct{})
		go func() { defer close(done); r.stepUpload(bg) }()
		Eventually(started).Should(BeClosed())
		r.OnPurge(promptcachesvc.Scope{Model16: "00000000000000ff"})
		Consistently(done, "100ms").ShouldNot(BeClosed())
		r.OnPurge(promptcachesvc.Scope{NSIDs: []string{nsA}})
		Eventually(done).Should(BeClosed())
		Expect(r.remote.committed()).To(BeEmpty())
		Expect(r.Usage().LastError).To(BeEmpty())
		Expect(r.Usage().Skipped).To(HaveKeyWithValue("purged", int64(1)))
	})

	Context("flushing before the exit", func() {
		It("uploads everything and retries a failure", func() {
			r.entry(nsA, seq(1, 64), 0)
			r.entry(nsB, seq(1, 64), 0)
			calls := 0
			r.remote.uploadErr = errors.New("hiccup")
			r.remote.onUpload = func(context.Context) {
				if calls++; calls == 2 {
					r.remote.mu.Lock()
					r.remote.uploadErr = nil
					r.remote.mu.Unlock()
				}
			}
			left, err := r.Flush(bg)
			Expect(err).ToNot(HaveOccurred())
			Expect(left).To(BeZero())
			Expect(r.remote.committed()).To(HaveLen(2))
		})

		It("ends with its context when the store hangs", func() {
			r.entry(nsA, seq(1, 64), 0)
			r.remote.onUpload = func(ctx context.Context) { <-ctx.Done() }
			r.remote.uploadErr = context.DeadlineExceeded
			ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
			defer cancel()
			left, err := r.Flush(ctx)
			Expect(err).To(HaveOccurred())
			Expect(left).To(Equal(1))
		})
	})

	It("runs: finds the files of before, sees a new one early, and stops", func() {
		r = newRig(WithClock(time.Now, realSleep))
		first := r.entry(nsA, seq(1, 64), time.Hour)
		ctx, cancel := context.WithCancel(bg)
		done := make(chan struct{})
		go func() { defer close(done); r.Run(ctx) }()
		Eventually(r.remote.committed, "5s").Should(ConsistOf(first))
		second := r.entry(nsB, seq(1, 64), 0)
		Eventually(r.remote.committed, "10s").Should(ConsistOf(first, second))
		cancel()
		Eventually(done, "5s").Should(BeClosed())
		Expect(r.Pull(bg, workerctl.PromptCachePullRequest{}).Reason).To(Equal("stopping"))
	})

	It("ignores a file it cannot read", func() {
		r.put(nameOf(nsA, seq(1, 64)), []byte("junk"), 0)
		r.drain()
		Expect(r.remote.tickets).To(BeEmpty())
		Expect(r.Usage().BacklogFiles).To(BeZero())
	})

	It("ends a reader with its context", func() {
		ctx, cancel := context.WithCancelCause(bg)
		cancel(errPurged)
		_, err := (&transferReader{ctx: ctx, r: io.LimitReader(nil, 0)}).Read(nil)
		Expect(err).To(MatchError(errPurged))
	})
})
