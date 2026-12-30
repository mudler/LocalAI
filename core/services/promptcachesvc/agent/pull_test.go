package agent

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

type fakeLink struct{ bps atomic.Int64 }

func (l *fakeLink) Observe(n int64, d time.Duration) { l.bps.Store(int64(float64(n) / d.Seconds())) }
func (l *fakeLink) Bps() float64                     { return float64(l.bps.Load()) }

// waiting is a gate that takes everything and lets the request wait.
func waiting(link *fakeLink, overrun bool) Gate {
	return Gate{
		Decide: func(in GateInput) GatePlan {
			p := GatePlan{Wait: in.MaxWait}
			for i := range in.Entries {
				p.Take = append(p.Take, i)
			}
			return p
		},
		Overrun: func(time.Duration, int64, int64, time.Duration) bool { return overrun },
		Link:    link,
	}
}

// endless gives half of an entry and then blocks until it is closed.
type endless struct {
	first  io.Reader
	closed chan struct{}
}

func (e *endless) Read(p []byte) (int, error) {
	if n, err := e.first.Read(p); err == nil {
		return n, nil
	}
	<-e.closed
	return 0, io.ErrClosedPipe
}

func (e *endless) Close() error {
	select {
	case <-e.closed:
	default:
		close(e.closed)
	}
	return nil
}

var _ = Describe("Pulling entries", func() {
	var (
		r    *rig
		link *fakeLink
	)
	bg := context.Background()
	BeforeEach(func() {
		link = &fakeLink{}
		link.bps.Store(1 << 30)
		r = newRig(WithGate(waiting(link, false)))
		r.manifest(modelDir, compat)
	})
	pull := func(refs ...workerctl.PromptCacheEntryRef) workerctl.PromptCachePullReply {
		return r.Pull(bg, workerctl.PromptCachePullRequest{Entries: refs, PromptTokens: 100, MaxWaitMs: 3000})
	}
	hang := func() {
		r.remote.onGet = func(_ context.Context, name string) (io.ReadCloser, error) {
			b := r.remote.objects[name]
			return &endless{first: bytes.NewReader(b[:len(b)/2]), closed: make(chan struct{})}, nil
		}
	}

	It("lands the file with its original last use and does not upload it", func() {
		e := r.central(nsA, seq(1, 64), time.Hour)
		got := pull(e)
		Expect(got).To(Equal(workerctl.PromptCachePullReply{Outcome: "pulled", Files: 1, Bytes: e.Size}))
		info, err := os.Stat(r.file(e.Name))
		Expect(err).ToNot(HaveOccurred())
		Expect(info.ModTime()).To(BeTemporally("~", r.clk.Now().Add(-time.Hour), 2*time.Second))
		r.drain()
		Expect(r.remote.tickets).To(BeEmpty())
		u := r.Usage()
		Expect(u.Pulled).To(Equal(int64(1)))
		Expect(u.PulledBytes).To(Equal(e.Size))

		Expect(pull(e).Outcome).To(Equal("have"))
	})

	Context("choosing entries", func() {
		It("takes none of another compat id, build or model", func() {
			other := r.central(nsA, seq(1, 64), 0)
			other.Name = "00000000000000ce" + other.Name[16:]
			pin := r.central(nsA, seq(1, 64), 0)
			pin.ModelDir = "00000000000000ab" + pin.ModelDir[16:]
			model := r.central(nsA, seq(1, 64), 0)
			model.ModelDir = "00000000000000aa-00000000000000ba"
			Expect(pull(other, pin, model).Outcome).To(Equal("no_match"))
			Expect(r.remote.gets).To(BeZero())
		})

		It("follows the newest manifest after an upgrade of the backend", func() {
			past := time.Now().Add(-time.Hour)
			Expect(os.Chtimes(filepath.Join(r.root, backend, modelDir, pc.ManifestName), past, past)).To(Succeed())
			r.manifest("00000000000000ab-"+model16, compat)
			Expect(pull(r.central(nsA, seq(1, 64), 0)).Outcome).To(Equal("no_match"))
		})

		It("waits for the manifest of a model that loads, no longer than it may", func() {
			m := filepath.Join(r.root, backend, modelDir, pc.ManifestName)
			Expect(os.Remove(m)).To(Succeed())
			e := r.central(nsA, seq(1, 64), 0)
			got := r.Pull(bg, workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{e}, PromptTokens: 9, MaxWaitMs: 60})
			Expect(got).To(Equal(workerctl.PromptCachePullReply{Outcome: "no_match", Reason: "no_manifest"}))
			time.AfterFunc(100*time.Millisecond, func() { _ = os.WriteFile(m, []byte(`{"compat":"`+compat+`"}`), 0o600) })
			Expect(pull(e).Outcome).To(Equal("pulled"))
		})

		It("takes the three newest", func() {
			var refs []workerctl.PromptCacheEntryRef
			for i := range int32(5) {
				refs = append(refs, r.central(nsA, seq(1000*i, 64), time.Duration(5-i)*time.Minute))
			}
			Expect(pull(refs...).Files).To(Equal(3))
			Expect(r.files()).To(ConsistOf(refs[4].Name, refs[3].Name, refs[2].Name))
		})

		It("stays under the size limit in total", func() {
			big, bigger, small := r.central(nsA, seq(1, 64), 0), r.central(nsA, seq(2, 64), time.Second), r.central(nsA, seq(3, 64), time.Minute)
			big.Size, bigger.Size = maxPullBytes-10_000, 20_000
			refs, _ := r.fitting(bg, workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{big, bigger, small}}, func() time.Duration { return 0 })
			Expect(refs).To(Equal([]workerctl.PromptCacheEntryRef{big, small}))
			big.Size = maxPullBytes + 1
			Expect(pull(big)).To(Equal(workerctl.PromptCachePullReply{Outcome: "no_match", Reason: "too_large"}))
		})

		It("refuses names outside the layout", func() {
			e := r.central(nsA, seq(1, 64), 0)
			e.Name = "../../../../etc/passwd"
			Expect(pull(e).Outcome).To(Equal("no_match"))
			e = r.central(nsA, seq(1, 64), 0)
			e.SHA256 = ""
			Expect(pull(e).Outcome).To(Equal("no_match"))
		})
	})

	DescribeTable("lands nothing of a corrupted object", func(corrupt func([]byte) []byte) {
		e := r.central(nsA, seq(1, 64), 0)
		r.remote.objects[e.Name] = corrupt(r.remote.objects[e.Name])
		got := pull(e)
		Expect(got.Outcome).To(Equal("error"))
		Expect(got.Reason).ToNot(BeEmpty())
		Expect(r.files()).To(BeEmpty())
		Expect(r.Usage().LastError).ToNot(BeEmpty())
		Expect(r.Usage().Pulled).To(BeZero())
	},
		Entry("other bytes", func(b []byte) []byte { b[len(b)-1]++; return b }),
		Entry("cut short", func(b []byte) []byte { return b[:len(b)-1] }),
		Entry("too long", func(b []byte) []byte { return append(b, 0) }),
	)

	DescribeTable("refuses", func(set func(), reason string) {
		r.change(set)
		got := r.Pull(bg, workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{r.central(nsA, seq(1, 64), 0)}, PurgeSeq: 4, PromptTokens: 9, MaxWaitMs: 100})
		Expect(got).To(Equal(workerctl.PromptCachePullReply{Outcome: "refused", Reason: reason}))
		Expect(r.remote.gets).To(BeZero())
	},
		Entry("while the disk is low", func() { r.through, r.st = 4, pc.StatePaused }, "paused_low_disk"),
		Entry("while the disk is full", func() { r.through, r.st = 4, pc.StateDisabled }, "disabled_disk_full"),
		Entry("before the first sweep", func() { r.through, r.st = 4, "" }, "unknown"),
		Entry("with a purge to apply", func() { r.through = 3 }, "purges_pending"),
		Entry("before the first sync", func() { r.through, r.synced = 4, false }, "purges_pending"),
		Entry("over a link with a data limit", func() { r.through, r.metered = 4, true }, "metered_link"),
		Entry("when the cluster copy is off", func() { r.through, r.set.Cluster = 4, nil }, "off"),
	)

	It("lands nothing when a purge comes during the transfer, nor right after it", func() {
		e := r.central(nsA, seq(1, 64), time.Minute)
		hang()
		replies := make(chan workerctl.PromptCachePullReply, 1)
		go func() { replies <- pull(e) }()
		Eventually(r.files).Should(HaveLen(1)) // the temporary file
		r.OnPurge(promptcachesvc.Scope{NSIDs: []string{nsA}})
		Expect(r.files()).To(BeEmpty(), "OnPurge returns after the transfer has stopped")
		Eventually(replies).Should(Receive(HaveField("Outcome", "error")))
		Expect(r.Usage().LastError).To(BeEmpty())

		r.remote.onGet = nil
		Expect(pull(e)).To(Equal(workerctl.PromptCachePullReply{Outcome: "refused", Reason: "purged"}))
		r.clk.Add(time.Minute)
		Expect(pull(r.central(nsA, seq(5, 64), 0)).Outcome).To(Equal("pulled"), "a newer entry of the namespace is fine")
	})

	It("downloads an entry once for two pulls", func() {
		e := r.central(nsA, seq(1, 64), 0)
		release := make(chan struct{})
		r.remote.onGet = func(_ context.Context, name string) (io.ReadCloser, error) {
			<-release
			return io.NopCloser(bytes.NewReader(r.remote.objects[name])), nil
		}
		replies := make(chan workerctl.PromptCachePullReply, 2)
		for range 2 {
			go func() { replies <- pull(e) }()
		}
		Consistently(replies, "100ms").ShouldNot(Receive())
		close(release)
		for range 2 {
			Eventually(replies).Should(Receive(HaveField("Outcome", "pulled")))
		}
		Expect(r.remote.gets).To(Equal(1))
	})

	Context("deciding to wait", func() {
		It("goes on in the background without a gate", func() {
			r = newRig()
			r.manifest(modelDir, compat)
			Expect(pull(r.central(nsA, seq(1, 64), 0)).Outcome).To(Equal("background"))
			Eventually(r.files).Should(HaveLen(1))
		})

		It("never waits for a prompt of unknown length", func() {
			e := r.central(nsA, seq(1, 64), 0)
			got := r.Pull(bg, workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{e}, MaxWaitMs: 3000})
			Expect(got.Outcome).To(Equal("background"))
			Eventually(func() int64 { return r.Usage().Pulled }).Should(Equal(int64(1)))
		})

		It("takes nothing when the gate says so", func() {
			g := waiting(link, false)
			g.Decide = func(GateInput) GatePlan { return GatePlan{Outcome: "slower"} }
			r = newRig(WithGate(g))
			r.manifest(modelDir, compat)
			Expect(pull(r.central(nsA, seq(1, 64), 0)).Outcome).To(Equal("slower"))
			Expect(r.remote.gets).To(BeZero())
		})

		It("returns at its limit and lands the file later", func() {
			e := r.central(nsA, seq(1, 64), 0)
			release := make(chan struct{})
			r.remote.onGet = func(_ context.Context, name string) (io.ReadCloser, error) {
				<-release
				return io.NopCloser(bytes.NewReader(r.remote.objects[name])), nil
			}
			got := r.Pull(bg, workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{e}, PromptTokens: 9, MaxWaitMs: 60})
			Expect(got).To(Equal(workerctl.PromptCachePullReply{Outcome: "background", Reason: "timeout"}))
			ctx, cancel := context.WithCancel(bg)
			time.AfterFunc(100*time.Millisecond, cancel)
			got = r.Pull(ctx, workerctl.PromptCachePullRequest{Entries: []workerctl.PromptCacheEntryRef{e}, PromptTokens: 9, MaxWaitMs: 3000})
			Expect(got.Reason).To(Equal("cancelled"))
			close(release)
			Eventually(r.files).Should(ConsistOf(e.Name))
		})

		It("stops waiting when the transfer turns out slower than computing", func() {
			r = newRig(WithGate(waiting(link, true)))
			r.manifest(modelDir, compat)
			hang()
			got := pull(r.central(nsA, seq(1, 64), 0))
			Expect(got).To(Equal(workerctl.PromptCachePullReply{Outcome: "background", Reason: "overrun"}))
		})

		It("measures an unknown link with the entry first", func() {
			link.bps.Store(0)
			Expect(pull(r.central(nsA, seq(1, 64), 0)).Outcome).To(Equal("pulled"))
			Expect(link.Bps()).To(BeNumerically(">", 0))
			Expect(r.remote.gets).To(Equal(2))
		})
	})

	Context("counting the use of a pulled file", func() {
		var e workerctl.PromptCacheEntryRef
		BeforeEach(func() {
			e = r.central(nsA, seq(1, 64), time.Hour)
			Expect(pull(e).Outcome).To(Equal("pulled"))
			r.drain()
			Expect(r.Usage().PullHits + r.Usage().PullMisses).To(BeZero())
		})

		It("is a hit when the backend touched it", func() {
			now := r.clk.Now()
			Expect(os.Chtimes(r.file(e.Name), now, now)).To(Succeed())
			r.drain()
			r.drain()
			Expect(r.Usage().PullHits).To(Equal(int64(1)))
		})

		It("is a hit when a longer entry replaced it", func() {
			r.entry(nsA, seq(1, 128), 0)
			Expect(os.Remove(r.file(e.Name))).To(Succeed())
			r.drain()
			Expect(r.Usage().PullHits).To(Equal(int64(1)))
		})

		It("is a miss after ten minutes", func() {
			r.clk.Add(missAfter)
			r.drain()
			Expect(r.Usage().PullMisses).To(Equal(int64(1)))
		})
	})

	It("slows a pull over a relay", func() {
		r.change(func() { r.relayed = true })
		b := content(seq(1, 64), 0, 5_000_000)
		e := r.central(nsA, seq(1, 64), 0)
		r.remote.objects[e.Name] = b
		e.Size, e.SHA256 = int64(len(b)), sum(b)
		start := r.clk.Now()
		Expect(pull(e).Outcome).To(Equal("pulled"))
		Expect(r.clk.Now().Sub(start)).To(BeNumerically("~", 2*time.Second, 400*time.Millisecond))
	})
})
