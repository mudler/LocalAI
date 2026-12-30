package promptcachesvc_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/cli/workerregistry"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/agent"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

// directRemote is the central store without the HTTP routes between.
type directRemote struct{ svc *cluster.Service }

func asWorkerError(err error) error {
	switch {
	case errors.Is(err, cluster.ErrPurgesPending):
		return workerregistry.ErrPromptCachePurgesPending
	case errors.Is(err, cluster.ErrPurged):
		return workerregistry.ErrPromptCachePurged
	case errors.Is(err, cluster.ErrNotRouted):
		return workerregistry.ErrPromptCacheNotRouted
	case errors.Is(err, cluster.ErrBusy):
		return workerregistry.ErrPromptCacheBusy
	case errors.Is(err, cluster.ErrOff):
		return workerregistry.ErrPromptCacheOff
	}
	return err
}

func (d directRemote) PromptCacheTicket(ctx context.Context, id string, r workerctl.PromptCacheTicketRequest) (workerctl.PromptCacheTicketReply, error) {
	t, err := d.svc.Ticket(ctx, id, r)
	return t, asWorkerError(err)
}

func (d directRemote) PromptCacheUpload(ctx context.Context, id string, t workerctl.PromptCacheTicketReply, body io.Reader, _ int64) error {
	return asWorkerError(d.svc.Upload(ctx, id, t.ID, body))
}

func (d directRemote) PromptCacheCommit(ctx context.Context, id string, ticket int64, supersedes []string) error {
	return asWorkerError(d.svc.Commit(ctx, id, ticket, supersedes))
}

func (d directRemote) PromptCacheUses(ctx context.Context, id string, refs []workerctl.PromptCacheEntryRef) error {
	return asWorkerError(d.svc.Touch(ctx, id, refs))
}

// PromptCacheDownload reads /api/node/<node>/prompt-cache/objects/<entry>.
func (d directRemote) PromptCacheDownload(ctx context.Context, url string) (io.ReadCloser, error) {
	entry, err := strconv.ParseInt(path.Base(url), 10, 64)
	if err != nil {
		return nil, err
	}
	node := path.Base(path.Dir(path.Dir(path.Dir(url))))
	r, _, err := d.svc.Open(ctx, node, entry)
	return r, asWorkerError(err)
}

// PromptCachePull makes the fleet the sender of the pulls too.
func (f *fleet) PromptCachePull(ctx context.Context, id string, req workerctl.PromptCachePullRequest, _ time.Duration) (*workerctl.PromptCachePullReply, error) {
	w, err := f.reach(id)
	if err != nil {
		return nil, err
	}
	r := w.agent.Pull(ctx, req)
	return &r, nil
}

// copying starts a worker with the agent of the cluster copy.
func (f *fleet) copying(id string, svc *cluster.Service) *fleetWorker {
	w := f.start(id)
	w.agent = agent.New(w.root, directRemote{svc}, w.half.Wire, w.half.Purged, nil,
		agent.WithNode(func() (string, string) { return id, w.incarnation }))
	w.half.AttachCopier(w.agent)
	return w
}

// v2Entry writes a complete cache file, which the agent can read.
func v2Entry(root, model, ns string, tokens int, at time.Time) string {
	GinkgoHelper()
	list := make([]int32, tokens)
	for i := range list {
		list[i] = int32(i)
	}
	var head, body bytes.Buffer
	for _, v := range []any{int32(-1), uint32(1), uint32(tokens), list, uint32(0)} {
		Expect(binary.Write(&body, binary.LittleEndian, v)).To(Succeed())
	}
	for _, v := range []any{uint32(0x48434143), uint32(2), uint64(tokens), uint64(0), uint64(body.Len()), uint64(64), uint64(0), uint64(0)} {
		Expect(binary.Write(&head, binary.LittleEndian, v)).To(Succeed())
	}
	content := append(append(head.Bytes(), body.Bytes()...), bytes.Repeat([]byte{7}, 64)...)
	dir := filepath.Join(root, "llama-cpp", "1111111111111111-"+promptcache.ModelID(model))
	Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, pc.ManifestName), []byte(`{"format":1,"compat":"cccccccccccccccc"}`), 0o600)).To(Succeed())
	p := filepath.Join(dir, "cccccccccccccccc-"+promptcache.NSID(promptcache.Salt(ns))+"-"+pc.PrefixHash32(list)+".cache")
	Expect(os.WriteFile(p, content, 0o600)).To(Succeed())
	Expect(os.Chtimes(p, at, at)).To(Succeed())
	return p
}

// spyStore is a CentralStore that notes its calls.
type spyStore struct {
	promptcachesvc.CentralStore
	purge func(promptcachesvc.Scope) error
}

func (s *spyStore) Purge(_ context.Context, sc promptcachesvc.Scope) (pc.Result, error) {
	return pc.Result{Files: 1, Bytes: 10}, s.purge(sc)
}

// cancellingLedger ends the request once the purge is in the log.
type cancellingLedger struct {
	*promptcachesvc.DBLedger
	cancel context.CancelFunc
}

func (l cancellingLedger) AddPurge(ctx context.Context, s promptcachesvc.Scope, at time.Time) (int64, error) {
	seq, err := l.DBLedger.AddPurge(ctx, s, at)
	l.cancel()
	return seq, err
}

var _ = Describe("the cluster copy of a distributed cluster", func() {
	const (
		model = "m.gguf"
		user  = "user:1"
	)
	var (
		ctx      context.Context
		ledger   *promptcachesvc.DBLedger
		workers  *fleet
		settings config.PromptCacheConfig
		svc      *cluster.Service
		front    *promptcachesvc.Distributed
		recent   time.Time
	)

	stored := func() []cluster.Entry {
		GinkgoHelper()
		var out []cluster.Entry
		Expect(svc.DB.Find(&out).Error).To(Succeed())
		return out
	}

	// copying starts a worker that serves the user.
	copying := func(id string) *fleetWorker {
		GinkgoHelper()
		Expect(svc.Routed(ctx, id, promptcache.ModelID(model), promptcache.NSID(promptcache.Salt(user)))).To(Succeed())
		return workers.copying(id, svc)
	}

	BeforeEach(func() {
		ctx = context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		raw, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(raw.Close)
		ledger, err = promptcachesvc.NewDBLedger(db)
		Expect(err).ToNot(HaveOccurred())
		objects, err := storage.NewFilesystemStore(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		settings = config.DefaultPromptCacheConfig()
		settings.Cluster = true
		svc, err = cluster.New(cluster.Service{
			DB: db, Objects: objects, Ledger: ledger, InstanceID: "f1",
			Settings: func() config.PromptCacheConfig { return settings },
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(svc.CheckStore(ctx)).To(Succeed())
		workers = newFleet()
		front = &promptcachesvc.Distributed{
			Ledger: ledger, Sender: workers, Peers: workers.peers, Store: svc,
			Settings: func() workerctl.PromptCacheSettings { return promptcachesvc.WireSettings(settings, false, 0) },
		}
		recent = time.Now().Add(-time.Minute)
	})

	It("restores on one worker what another one wrote", func() {
		a, b := copying("a"), copying("b")
		file := v2Entry(a.root, model, user, 64, recent)
		// The model is loaded on b too, with another conversation.
		v2Entry(b.root, model, "user:2", 32, recent)
		Expect(front.Tick(ctx)).To(Succeed())
		left, err := a.agent.Flush(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(left).To(BeZero())
		Expect(stored()).To(HaveLen(1))

		p := promptcachesvc.NewPuller(svc, workers, func() bool { return true }, ledger.LastSeq)
		hinted := distributedhdr.WithPromptCacheHint(ctx, distributedhdr.PromptCacheHint{NSID: promptcache.NSID(promptcache.Salt(user)), PromptTokens: 64})
		p.BeforeInference(hinted, "b", promptcache.ModelID(model))
		rel, err := filepath.Rel(a.root, file)
		Expect(err).ToNot(HaveOccurred())
		Eventually(filepath.Join(b.root, rel)).Should(BeAnExistingFile())
		Eventually(func() int64 { return b.agent.Usage().Pulled }).Should(BeEquivalentTo(1))
	})

	// A worker with the credentials of the bucket can write it behind the back
	// of the frontends.
	It("never loads an object that was changed or added in the store", func() {
		a, b := copying("a"), copying("b")
		file := v2Entry(a.root, model, user, 64, recent)
		local := v2Entry(b.root, model, "user:2", 32, recent) // the model is loaded on b too
		Expect(front.Tick(ctx)).To(Succeed())
		_, err := a.agent.Flush(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(stored()).To(HaveLen(1))
		good, err := os.ReadFile(file)
		Expect(err).ToNot(HaveOccurred())
		forged := bytes.Clone(good) // the same prompt and size, another state
		forged[len(forged)-1] ^= 1
		Expect(svc.Objects.Put(ctx, stored()[0].Object, bytes.NewReader(forged))).To(Succeed())
		planted := strings.Replace(stored()[0].Object, stored()[0].Compat16, "ffffffffffffffff", 1)
		Expect(svc.Objects.Put(ctx, planted, bytes.NewReader(good))).To(Succeed())

		p := promptcachesvc.NewPuller(svc, workers, func() bool { return true }, ledger.LastSeq)
		hinted := distributedhdr.WithPromptCacheHint(ctx, distributedhdr.PromptCacheHint{NSID: promptcache.NSID(promptcache.Salt(user)), PromptTokens: 64})
		p.BeforeInference(hinted, "b", promptcache.ModelID(model))
		Eventually(func() string { return b.agent.Usage().LastError }).Should(ContainSubstring("does not match its hash"))
		found := []string{}
		Expect(filepath.WalkDir(b.root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.Contains(path, ".cache") {
				found = append(found, path)
			}
			return err
		})).To(Succeed())
		Expect(found).To(ConsistOf(local))
	})

	DescribeTable("a purge while a worker is offline empties the store at once, and the worker never uploads the entry again",
		func(prune bool) {
			a := copying("a")
			file := v2Entry(a.root, model, user, 64, recent)
			Expect(front.Tick(ctx)).To(Succeed())
			_, err := a.agent.Flush(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(stored()).To(HaveLen(1))

			workers.setOnline("a", false)
			res, err := front.Purge(ctx, promptcachesvc.NamespaceScope(user))
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Files).To(Equal(1), "the copy in the store")
			Expect(stored()).To(BeEmpty())
			Expect(file).To(BeAnExistingFile())
			if prune {
				front.Retention = time.Nanosecond
				time.Sleep(time.Millisecond)
				Expect(front.Tick(ctx)).To(Succeed())
				rows, err := ledger.Nodes(ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(rows["a"].FullPurgeAt).ToNot(BeNil())
			}

			By("starting again with the file still on the disk")
			a = copying("a")
			_, err = a.agent.Flush(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(stored()).To(BeEmpty(), "no upload before the first sync")
			workers.setOnline("a", true)
			Expect(front.Tick(ctx)).To(Succeed())
			Expect(file).ToNot(BeAnExistingFile())
			_, err = a.agent.Flush(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(stored()).To(BeEmpty())
		},
		Entry("with the purge in the log", false),
		Entry("with a purge log that was pruned", true),
	)

	It("lets a restarted worker pull again when no purge is new", func() {
		copying("a")
		_, err := front.Purge(ctx, promptcachesvc.NamespaceScope("user:9"))
		Expect(err).ToNot(HaveOccurred())
		last, err := ledger.LastSeq(ctx)
		Expect(err).ToNot(HaveOccurred())

		a := copying("a") // the process that applied the purge is gone
		_, synced := a.half.Purged()
		Expect(synced).To(BeFalse())
		Expect(front.Tick(ctx)).To(Succeed())
		through, synced := a.half.Purged()
		Expect(synced).To(BeTrue())
		Expect(through).To(Equal(last))
	})

	It("does not take a purge that failed as applied", func() {
		half := promptcachesvc.NewWorker(false, "i")
		half.Attach(promptcachesvc.NewNode(GinkgoT().TempDir(), "", half.Settings))
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		r := half.Sync(canceled, workerctl.PromptCacheSyncRequest{PurgedThrough: 3, Purges: []workerctl.PromptCachePurge{{Seq: 4, All: true}}})
		Expect(r.Success).To(BeFalse())
		through, synced := half.Purged()
		Expect(synced).To(BeFalse())
		Expect(through).To(BeZero())
	})

	It("purges the log, then the store, then the workers, and an error of the store stops none", func() {
		a := copying("a")
		file := v2Entry(a.root, model, user, 64, recent)
		Expect(front.Tick(ctx)).To(Succeed())
		broken := errors.New("bucket is away")
		front.Store = &spyStore{purge: func(s promptcachesvc.Scope) error {
			Expect(s.NSIDs).To(HaveLen(1))
			last, err := ledger.LastSeq(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(last).To(BeEquivalentTo(1), "the log has the purge already")
			Expect(file).To(BeAnExistingFile(), "the workers come last")
			return broken
		}}
		res, err := front.Purge(ctx, promptcachesvc.NamespaceScope(user))
		Expect(err).To(MatchError(broken))
		Expect(file).ToNot(BeAnExistingFile())
		Expect(res.Files).To(Equal(2), "one of the store and one of the worker")
	})

	It("empties the store also when the client goes away right after the log entry", func() {
		a := copying("a")
		v2Entry(a.root, model, user, 64, recent)
		Expect(front.Tick(ctx)).To(Succeed())
		_, err := a.agent.Flush(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(stored()).To(HaveLen(1))
		request, gone := context.WithCancel(ctx)
		front.Ledger = cancellingLedger{ledger, gone}
		_, _ = front.Purge(request, promptcachesvc.NamespaceScope(user))
		Expect(stored()).To(BeEmpty())
	})

	It("reports the store, what each worker does and why one does nothing", func() {
		a := copying("a")
		v2Entry(a.root, model, user, 64, recent)
		workers.start("old") // a version without the cluster copy
		workers.start("away")
		workers.setOnline("away", false)
		Expect(front.Tick(ctx)).To(Succeed())
		_, err := a.agent.Flush(ctx)
		Expect(err).ToNot(HaveOccurred())
		a.node = promptcachesvc.NewNode(a.root, "", a.half.Settings, promptcachesvc.WithStats(fixedStats{free: 30 * gib, total: 1000 * gib}))
		a.half.Attach(a.node)
		_, err = a.node.Sweep(ctx)
		Expect(err).ToNot(HaveOccurred())

		front.StoreStatus = func(context.Context) *promptcachesvc.ClusterStatus {
			return &promptcachesvc.ClusterStatus{Enabled: true}
		}
		rep, err := promptcachesvc.Report(ctx, front, true, false, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Cluster).ToNot(BeNil())
		Expect(rep.Cluster.Enabled).To(BeTrue())
		Expect(rep.Nodes[0].Cluster.Supported).To(BeTrue())
		Expect(rep.Nodes[0].Cluster.UploadedBytes).To(BeNumerically(">", 0))
		Expect(rep.Nodes[0].Status.State).To(Equal(pc.StatePaused))
		Expect(rep.Nodes[1].Cluster).To(Equal(&promptcachesvc.NodeClusterStatus{Supported: false}))
		Expect(rep.Nodes[2].Cluster).To(BeNil(), "nothing is known of a worker that is away")

		front.StoreStatus = nil
		rep, err = promptcachesvc.Report(ctx, front, true, false, nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Cluster).To(BeNil())
		Expect(rep.Nodes[0].Cluster).To(BeNil())
	})

	It("writes a prefix on its first use with the copy on, on its second use without", func() {
		w := workers.start("a")
		Expect(front.Tick(ctx)).To(Succeed())
		Expect(w.node.BackendEnv()).To(HaveKeyWithValue(config.EnvPromptCacheMinReuse, "1"))
		settings.Cluster = false
		Expect(front.Tick(ctx)).To(Succeed())
		Expect(w.node.BackendEnv()).To(HaveKeyWithValue(config.EnvPromptCacheMinReuse, "2"))
	})
})
