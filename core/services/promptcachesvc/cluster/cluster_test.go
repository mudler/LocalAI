package cluster_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

const (
	node    = "node-a"
	other   = "node-b"
	pin     = "00000000000000aa"
	model   = "1111111111111111"
	model2  = "2222222222222222"
	compat  = "cccccccccccccccc"
	compat2 = "dddddddddddddddd"
	user1   = "aaaaaaaaaaaaaaaa"
	user2   = "bbbbbbbbbbbbbbbb"
)

// memStore is an object store in memory. deleted keeps the order of deletions.
type memStore struct {
	mu        sync.Mutex
	data      map[string][]byte
	modified  map[string]time.Time
	deleted   []string
	deleteErr error
	now       func() time.Time
	// gets counts the reads; open and maxOpen the ones at the same time.
	gets, open, maxOpen int
}

func (m *memStore) Put(_ context.Context, key string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key], m.modified[key] = b, m.now()
	return nil
}

func (m *memStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	m.gets++
	m.open++
	m.maxOpen = max(m.maxOpen, m.open)
	return &openObject{bytes.NewReader(b), m}, nil
}

type openObject struct {
	io.Reader
	m *memStore
}

func (o *openObject) Close() error {
	time.Sleep(time.Millisecond) // so that readers overlap when nothing stops them
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	o.m.open--
	return nil
}

func (m *memStore) reads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gets
}

func (m *memStore) readers() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maxOpen
}

func (m *memStore) Head(_ context.Context, key string) (*storage.ObjectMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &storage.ObjectMeta{Key: key, Size: int64(len(b)), LastModified: m.modified[key]}, nil
}

func (m *memStore) Exists(_ context.Context, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.data[key]
	return ok, nil
}

func (m *memStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleteErr != nil {
		return m.deleteErr
	}
	if _, ok := m.data[key]; ok {
		m.deleted = append(m.deleted, key)
	}
	delete(m.data, key)
	return nil
}

func (m *memStore) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	for _, k := range m.keys() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (m *memStore) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for k := range m.data {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// entries are the keys without the marker of the store.
func (m *memStore) entries() []string {
	return slices.DeleteFunc(m.keys(), func(k string) bool { return strings.HasSuffix(k, ".store-id") })
}

func (m *memStore) set(key string, b []byte, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key], m.modified[key] = b, at
}

func (m *memStore) failDeletes(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteErr = err
}

func (m *memStore) deletions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.deleted)
}

// s3Store is a memStore that presigns, as the S3 store does.
type s3Store struct{ *memStore }

func (s3Store) PresignPut(_ context.Context, key string, _ int64, sha string, _ time.Duration) (string, http.Header, error) {
	return "https://s3.example/" + key, http.Header{"X-Sha": {sha}}, nil
}

func (s3Store) PresignGet(_ context.Context, key string, _ time.Duration) (string, error) {
	return "https://s3.example/get/" + key, nil
}

// diskStore is a memStore on a disk with little free space.
type diskStore struct {
	*memStore
	free uint64
}

func (d diskStore) FreeBytes() (uint64, error) { return d.free, nil }

// keyOf is the object that a presigned URL is for.
func keyOf(url string) string { return strings.TrimPrefix(url, "https://s3.example/") }

// tokens is the prompt of n tokens. A longer one extends a shorter one.
func tokens(n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = int32(i)
	}
	return out
}

// file is a cache file (format version 2) of a prompt of n tokens.
func file(n int, state string) string {
	var list, out bytes.Buffer
	for _, v := range []any{int32(-1), uint32(1), uint32(n), tokens(n), uint32(0)} {
		Expect(binary.Write(&list, binary.LittleEndian, v)).To(Succeed())
	}
	for _, v := range []any{uint32(0x48434143), uint32(2), uint64(n), uint64(0), uint64(list.Len()), uint64(len(state)), uint64(0), uint64(0)} {
		Expect(binary.Write(&out, binary.LittleEndian, v)).To(Succeed())
	}
	return out.String() + list.String() + state
}

// mib is a state that makes the file of n tokens 1 MiB.
func mib(n int) string { return strings.Repeat("x", 1<<20-len(file(n, ""))) }

func fileName(compat, ns string, n int) string {
	return compat + "-" + ns + "-" + pc.PrefixHash32(tokens(n)) + ".cache"
}

// ref is an entry whose file holds n tokens and state.
func ref(model, compat, ns string, n int, state string, age time.Duration) workerctl.PromptCacheEntryRef {
	body := file(n, state)
	sum := sha256.Sum256([]byte(body))
	return workerctl.PromptCacheEntryRef{
		Backend: "llama-cpp", ModelDir: pin + "-" + model, Name: fileName(compat, ns, n),
		Size: int64(len(body)), NTokens: int64(n), SHA256: hex.EncodeToString(sum[:]), PrefillTPS: 900, AgeMs: age.Milliseconds(),
	}
}

func storeSpecs(openDB func() *gorm.DB) {
	var (
		ctx      context.Context
		db       *gorm.DB
		ledger   *promptcachesvc.DBLedger
		objects  *memStore
		settings config.PromptCacheConfig
		clock    time.Time
		live     []string
		svc      *cluster.Service
	)

	frontend := func(id string, o storage.ObjectStore) *cluster.Service {
		GinkgoHelper()
		s, err := cluster.New(cluster.Service{
			DB: db, Objects: o, Ledger: ledger, InstanceID: id,
			Settings: func() config.PromptCacheConfig { return settings },
			Live:     func(context.Context) ([]string, error) { return live, nil },
			Now:      func() time.Time { return clock },
		})
		Expect(err).NotTo(HaveOccurred())
		return s
	}
	newStore := func() *memStore {
		return &memStore{data: map[string][]byte{}, modified: map[string]time.Time{}, now: func() time.Time { return clock }}
	}
	// synced says that a node applied every purge of the log.
	synced := func(id string) {
		GinkgoHelper()
		last, err := ledger.LastSeq(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(ledger.RecordSync(ctx, promptcachesvc.NodeSync{NodeID: id, Incarnation: id + "-1", PurgedThrough: last}, nil)).To(Succeed())
	}
	// routed says that a frontend sent a request of the user to a node.
	routed := func(id, model, ns string) {
		GinkgoHelper()
		Expect(svc.Routed(ctx, id, model, ns)).To(Succeed())
	}
	ticket := func(s *cluster.Service, id string, r workerctl.PromptCacheEntryRef) (workerctl.PromptCacheTicketReply, error) {
		return s.Ticket(ctx, id, workerctl.PromptCacheTicketRequest{Incarnation: id + "-1", Entry: r})
	}
	// put stores an entry from end to end and returns its ticket.
	put := func(model, compat, ns string, n int, body string, age time.Duration, supersedes ...string) workerctl.PromptCacheTicketReply {
		GinkgoHelper()
		t, err := ticket(svc, node, ref(model, compat, ns, n, body, age))
		Expect(err).NotTo(HaveOccurred())
		Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(n, body)))).To(Succeed())
		Expect(svc.Commit(ctx, node, t.ID, supersedes)).To(Succeed())
		return t
	}
	purge := func(s promptcachesvc.Scope, at time.Time) {
		GinkgoHelper()
		_, err := ledger.AddPurge(ctx, s, at)
		Expect(err).NotTo(HaveOccurred())
	}
	names := func(model, ns string) []string {
		GinkgoHelper()
		refs, err := svc.Candidates(ctx, model, ns, 16)
		Expect(err).NotTo(HaveOccurred())
		out := []string{}
		for _, r := range refs {
			out = append(out, r.Name)
		}
		return out
	}
	// grant allows a node to read the entries of a namespace.
	grant := func(s *cluster.Service, id, model, ns string) []workerctl.PromptCacheEntryRef {
		GinkgoHelper()
		refs, err := s.Candidates(ctx, model, ns, 16)
		Expect(err).NotTo(HaveOccurred())
		refs, err = s.Grant(ctx, id, refs)
		Expect(err).NotTo(HaveOccurred())
		return refs
	}
	open := func(s *cluster.Service, id string, entry int64) error {
		r, _, err := s.Open(ctx, id, entry)
		if err == nil {
			_ = r.Close()
		}
		return err
	}
	// objectOf is the object of a ticket.
	objectOf := func(id int64) string {
		GinkgoHelper()
		var e cluster.Entry
		Expect(db.Take(&e, id).Error).To(Succeed())
		return e.Object
	}
	rows := func() []cluster.Entry {
		GinkgoHelper()
		var out []cluster.Entry
		Expect(db.Order("id").Find(&out).Error).To(Succeed())
		return out
	}

	BeforeEach(func() {
		ctx = context.Background()
		db = openDB()
		var err error
		ledger, err = promptcachesvc.NewDBLedger(db)
		Expect(err).NotTo(HaveOccurred())
		clock = time.Now().Truncate(time.Millisecond)
		live = []string{"fe-1"}
		settings = config.DefaultPromptCacheConfig()
		settings.Cluster = true
		objects = newStore()
		svc = frontend("fe-1", objects)
		Expect(svc.CheckStore(ctx)).To(Succeed())
		synced(node)
		synced(other)
		for _, id := range []string{node, other} {
			for _, m := range []string{model, model2} {
				for _, u := range []string{user1, user2} {
					routed(id, m, u)
				}
			}
		}
	})

	Describe("tickets", func() {
		It("offers an entry only after its commit, with the last use of its origin", func() {
			r := ref(model, compat, user1, 100, "state", time.Minute)
			t, err := ticket(svc, node, r)
			Expect(err).NotTo(HaveOccurred())
			Expect(t.Have).To(BeFalse())
			Expect(t.URL).To(Equal(fmt.Sprintf("/api/node/%s/prompt-cache/objects/%d", node, t.ID)))
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(100, "state")))).To(Succeed())
			Expect(names(model, user1)).To(BeEmpty())

			Expect(svc.Commit(ctx, node, t.ID, nil)).To(Succeed())
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(Succeed(), "the answer to a commit can be lost")
			got, err := svc.Candidates(ctx, model, user1, 16)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			Expect(got[0].AgeMs).To(Equal(int64(60_000)))
			Expect(got[0].SHA256).To(Equal(r.SHA256))
			Expect(got[0].NTokens).To(Equal(int64(100)))
			Expect(got[0].PrefillTPS).To(Equal(900.0))
			Expect(got[0].URL).To(BeEmpty(), "nobody may read it yet")
			Expect(objects.entries()).To(ConsistOf(HavePrefix("prompt-cache/llama-cpp/" + r.ModelDir + "/" + r.Name + ".")))

			got, err = svc.Grant(ctx, other, got)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			Expect(got[0].URL).To(Equal(fmt.Sprintf("/api/node/%s/prompt-cache/objects/%d", other, t.ID)))
			rd, e, err := svc.Open(ctx, other, t.ID)
			Expect(err).NotTo(HaveOccurred())
			b, err := io.ReadAll(rd)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(b)).To(Equal(file(100, "state")))
			Expect(e.SizeBytes).To(Equal(int64(len(b))))
			Expect(names(model, user2)).To(BeEmpty(), "another namespace")
			Expect(names(model2, user1)).To(BeEmpty(), "another model")
		})

		It("has an entry already, and only moves its last use forward", func() {
			put(model, compat, user1, 100, "state", time.Minute)
			age := func() int64 {
				got, err := svc.Candidates(ctx, model, user1, 1)
				Expect(err).NotTo(HaveOccurred())
				return got[0].AgeMs
			}
			again, err := ticket(svc, other, ref(model, compat, user1, 100, "state", 2*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(again.Have).To(BeTrue())
			Expect(again.ID).To(BeZero())
			Expect(age()).To(Equal(int64(60_000)))
			_, err = ticket(svc, other, ref(model, compat, user1, 100, "state", 10*time.Second))
			Expect(err).NotTo(HaveOccurred())
			Expect(age()).To(Equal(int64(10_000)))

			Expect(svc.Touch(ctx, other, []workerctl.PromptCacheEntryRef{ref(model, compat, user1, 100, "state", time.Hour)})).To(Succeed())
			Expect(age()).To(Equal(int64(10_000)))
			Expect(svc.Touch(ctx, other, []workerctl.PromptCacheEntryRef{{Name: "../x"}, ref(model, compat, user1, 100, "state", 2*time.Second)})).To(Succeed())
			Expect(age()).To(Equal(int64(2_000)))
		})

		It("refuses bytes that are not the ones of the ticket", func() {
			for body, want := range map[string]error{file(100, "stat"): cluster.ErrMismatch, file(100, "STATE"): cluster.ErrMismatch, file(100, "state") + " and more": cluster.ErrTooLarge} {
				t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", 0))
				Expect(err).NotTo(HaveOccurred())
				Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(body))).To(MatchError(want), body)
				Expect(objects.entries()).To(BeEmpty())
				Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrMismatch))
				Expect(rows()).To(BeEmpty())
			}
		})

		It("removes row and object when the stored object has another size or was never checked", func() {
			r := ref(model, compat, user1, 100, "state", 0)
			t, err := ticket(svc, node, r)
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(100, "state")))).To(Succeed())
			objects.set(objectOf(t.ID), []byte("st"), clock)
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrMismatch))
			Expect(rows()).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())

			t, err = ticket(svc, node, r)
			Expect(err).NotTo(HaveOccurred())
			objects.set(objectOf(t.ID), []byte(file(100, "STATE")), clock)
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrMismatch))
			Expect(rows()).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())
		})

		It("keeps a ticket to its node", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, other, t.ID, strings.NewReader(file(100, "state")))).To(MatchError(cluster.ErrExpired))
			Expect(svc.Commit(ctx, other, t.ID, nil)).To(MatchError(cluster.ErrExpired))
			Expect(rows()).To(HaveLen(1), "the ticket of the first node stays")

			_, err = ticket(svc, other, ref(model, compat, user1, 100, "state", 0))
			Expect(err).To(MatchError(cluster.ErrBusy))
			clock = clock.Add(cluster.URLTTL)
			_, err = ticket(svc, other, ref(model, compat, user1, 100, "state", 0))
			Expect(err).NotTo(HaveOccurred(), "the first node gave up")
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrExpired))
		})

		It("limits the size by the kind of the store, the quota and the cap", func() {
			settings.ClusterMaxSizeMiB = 20 << 10
			r := ref(model, compat, user1, 100, "state", 0)
			r.Size = cluster.MaxS3ObjectBytes + 1
			_, err := ticket(svc, node, r)
			Expect(err).NotTo(HaveOccurred())

			s3 := frontend("fe-1", s3Store{objects})
			r.Name = fileName(compat, user1, 101)
			_, err = ticket(s3, node, r)
			Expect(err).To(MatchError(cluster.ErrTooLarge))
			settings.ClusterUserQuotaMiB = 1
			_, err = ticket(svc, node, r)
			Expect(err).To(MatchError(cluster.ErrTooLarge))
			settings.ClusterUserQuotaMiB, settings.ClusterMaxSizeMiB = 0, 1
			_, err = ticket(svc, node, r)
			Expect(err).To(MatchError(cluster.ErrTooLarge))
		})

		It("hands out presigned URLs when the store has them", func() {
			s3 := frontend("fe-1", s3Store{objects})
			r := ref(model, compat, user1, 100, "state", 0)
			t, err := ticket(s3, node, r)
			Expect(err).NotTo(HaveOccurred())
			key := objectOf(t.ID)
			Expect(key).To(HavePrefix("prompt-cache/llama-cpp/" + r.ModelDir + "/" + r.Name + "."))
			Expect(t.URL).To(Equal("https://s3.example/" + key))
			Expect(t.Header.Get("X-Sha")).To(Equal(r.SHA256))
			objects.set(key, []byte(file(100, "state")), clock)
			Expect(s3.Commit(ctx, node, t.ID, nil)).To(Succeed())
			got, err := s3.Candidates(ctx, model, user1, 16)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			Expect(got[0].URL).To(BeEmpty())
			got, err = s3.Grant(ctx, node, got)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			Expect(got[0].URL).To(Equal("https://s3.example/get/" + key))
			u, err := s3.Usage(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(u.Kind).To(Equal(cluster.KindS3))
			Expect(u.MaxBytes).To(Equal(cluster.DefaultS3MaxBytes))
		})

		It("refuses names outside the cache layout", func() {
			for _, change := range []func(*workerctl.PromptCacheEntryRef){
				func(r *workerctl.PromptCacheEntryRef) { r.Backend = ".." },
				func(r *workerctl.PromptCacheEntryRef) { r.ModelDir = "../" + r.ModelDir },
				func(r *workerctl.PromptCacheEntryRef) { r.Name += ".tmp" },
				func(r *workerctl.PromptCacheEntryRef) { r.Name = "manifest.json" },
				func(r *workerctl.PromptCacheEntryRef) { r.SHA256 = "abc" },
				func(r *workerctl.PromptCacheEntryRef) { r.Size = 0 },
			} {
				r := ref(model, compat, user1, 100, "state", 0)
				change(&r)
				_, err := ticket(svc, node, r)
				Expect(err).To(MatchError(cluster.ErrBadEntry))
			}
		})

		It("supersedes only shorter entries of the same conversation space", func() {
			put(model, compat, user1, 100, "a", time.Minute)
			put(model, compat, user1, 300, "b", time.Minute)
			put(model, compat, user2, 100, "c", time.Minute)
			put(model, compat2, user1, 101, "d", time.Minute)
			put(model2, compat, user1, 102, "e", time.Minute)

			t, err := ticket(svc, node, ref(model, compat, user1, 200, "f", 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(t.Older).To(Equal([]workerctl.PromptCacheOlder{{Name: fileName(compat, user1, 100), NTokens: 100}}))
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(200, "f")))).To(Succeed())
			Expect(svc.Commit(ctx, node, t.ID, []string{
				fileName(compat, user1, 100), fileName(compat, user1, 200), fileName(compat, user1, 300),
				fileName(compat, user2, 100), fileName(compat2, user1, 101), fileName(compat, user1, 102),
			})).To(Succeed())
			Expect(names(model, user1)).To(ConsistOf(fileName(compat, user1, 200), fileName(compat, user1, 300), fileName(compat2, user1, 101)))
			Expect(names(model, user2)).To(HaveLen(1))
			Expect(names(model2, user1)).To(HaveLen(1))
			Expect(objects.entries()).To(HaveLen(5))
		})

		It("does nothing while the switch is off", func() {
			put(model, compat, user1, 100, "state", 0)
			settings.Cluster = false
			_, err := ticket(svc, node, ref(model, compat, user1, 200, "x", 0))
			Expect(err).To(MatchError(cluster.ErrOff))
			Expect(svc.Commit(ctx, node, 1, nil)).To(MatchError(cluster.ErrOff))
			Expect(svc.Upload(ctx, node, 1, strings.NewReader(""))).To(MatchError(cluster.ErrOff))
			_, _, err = svc.Open(ctx, node, 1)
			Expect(err).To(MatchError(cluster.ErrOff))
			Expect(names(model, user1)).To(BeEmpty())
			Expect(rows()).To(HaveLen(1))
		})
	})

	Describe("a purge that was interrupted after its log entry", func() {
		DescribeTable("is finished by the sweep", func(sc promptcachesvc.Scope) {
			put(model, compat, user1, 100, "one", time.Minute)
			put(model2, compat, user2, 100, "two", time.Minute)
			purge(sc, clock)
			clock = clock.Add(time.Minute)
			settings.Cluster = false // also when the copy is off by then
			Expect(svc.Sweep(ctx)).To(Succeed())
			left := []string{model2 + user2}
			if sc.All {
				left = nil
			}
			var entries, routes []string
			for _, e := range rows() {
				entries = append(entries, e.Model16+e.NSID)
			}
			var all []cluster.Route
			Expect(db.Find(&all).Error).To(Succeed())
			for _, r := range all {
				routes = append(routes, r.Model16+r.NSID)
			}
			Expect(entries).To(ConsistOf(left))
			Expect(objects.entries()).To(HaveLen(len(left)))
			Expect(routes).NotTo(ContainElement(model + user1))
			if !sc.All {
				Expect(routes).To(ContainElement(model2 + user2))
			}
		},
			Entry("of everything", promptcachesvc.Scope{All: true}),
			Entry("of a model", promptcachesvc.Scope{Model16: model}),
			Entry("of a namespace", promptcachesvc.Scope{NSIDs: []string{"eeeeeeeeeeeeeeee", user1}}),
		)

		It("also covers an entry that a worker used after it", func() {
			t := put(model, compat, user1, 100, "state", time.Minute)
			purge(promptcachesvc.Scope{NSIDs: []string{user1}}, clock)
			clock = clock.Add(2 * time.Minute)
			routed(node, model, user1) // a request that the worker served from its own copy
			Expect(svc.Touch(ctx, node, []workerctl.PromptCacheEntryRef{ref(model, compat, user1, 100, "state", 0)})).To(Succeed())
			grant(svc, other, model, user1)
			Expect(open(svc, other, t.ID)).To(MatchError(cluster.ErrNotFound))
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(rows()).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())
		})

		It("leaves what came after it", func() {
			purge(promptcachesvc.Scope{All: true}, clock)
			clock = clock.Add(time.Minute)
			synced(node)
			routed(node, model, user1)
			clock = clock.Add(time.Minute)
			routed(node, model, user1)
			put(model, compat, user1, 100, "state", 0)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(names(model, user1)).To(HaveLen(1))
			_, err := ticket(svc, node, ref(model, compat, user1, 200, "state", 0))
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("a new holder of the name of a node", func() {
		It("gets no right of the former one", func() {
			put(model, compat, user1, 100, "one", time.Minute)
			refs := grant(svc, node, model, user1)
			Expect(refs).To(HaveLen(1))
			grant(svc, other, model, user1)
			t, err := ticket(svc, node, ref(model, compat, user1, 200, "state", 0))
			Expect(err).NotTo(HaveOccurred())

			Expect(svc.ForgetNode(ctx, node)).To(Succeed())
			Expect(open(svc, node, rows()[0].ID)).To(MatchError(cluster.ErrNotFound))
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(200, "state")))).NotTo(Succeed())
			_, err = ticket(svc, node, ref(model, compat, user1, 300, "state", 0))
			Expect(err).To(MatchError(cluster.ErrNotRouted))

			Expect(names(model, user1)).To(HaveLen(1), "the entries stay")
			Expect(open(svc, other, rows()[0].ID)).To(Succeed(), "another node keeps its rights")
			_, err = ticket(svc, other, ref(model, compat, user1, 300, "state", 0))
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("a question before the hash", func() {
		It("gets the refusals and what the store has, and reserves nothing", func() {
			ask := func(id, ns string) (workerctl.PromptCacheTicketReply, error) {
				r := ref(model, compat, ns, 100, "state", 0)
				r.SHA256 = ""
				return ticket(svc, id, r)
			}
			_, err := ask(node, "ffffffffffffffff")
			Expect(err).To(MatchError(cluster.ErrNotRouted))
			Expect(ask(node, user1)).To(Equal(workerctl.PromptCacheTicketReply{}))
			Expect(rows()).To(BeEmpty())
			put(model, compat, user1, 100, "state", 0)
			Expect(ask(other, user1)).To(Equal(workerctl.PromptCacheTicketReply{Have: true}))
		})
	})

	Describe("a repeated commit", func() {
		It("reads the file again only when there is a shorter entry to delete, and few at a time", func() {
			t := put(model, compat, user1, 200, "state", 0)
			before := objects.reads()
			for range 5 {
				Expect(svc.Commit(ctx, node, t.ID, []string{fileName(compat, user1, 100)})).To(Succeed())
			}
			Expect(objects.reads()).To(Equal(before))

			// An entry that the longer one does not extend stays a candidate.
			put(model, compat, user1, 100, "a", time.Minute)
			diverged := strings.Replace(fileName(compat, user1, 100), pc.PrefixHash32(tokens(100)), strings.Repeat("0", 32), 1)
			Expect(db.Model(&cluster.Entry{}).Where("n_tokens = 100").Update("name", diverged).Error).To(Succeed())
			var wg sync.WaitGroup
			for range 12 {
				wg.Go(func() {
					defer GinkgoRecover()
					Expect(svc.Commit(ctx, node, t.ID, []string{diverged})).To(Succeed())
				})
			}
			wg.Wait()
			Expect(objects.readers()).To(BeNumerically("<=", 2))
		})
	})

	Describe("a late upload", func() {
		const theirs, late = "theirs", "late"

		takeOver := func(s *cluster.Service) workerctl.PromptCacheTicketReply {
			GinkgoHelper()
			clock = clock.Add(cluster.URLTTL)
			t, err := ticket(s, other, ref(model, compat, user1, 100, theirs, 0))
			Expect(err).NotTo(HaveOccurred())
			return t
		}

		It("cannot replace the entry of the node that took over", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, late, 0))
			Expect(err).NotTo(HaveOccurred())
			var second workerctl.PromptCacheTicketReply
			body := readFunc(func() {
				second = takeOver(svc)
				Expect(svc.Upload(ctx, other, second.ID, strings.NewReader(file(100, theirs)))).To(Succeed())
				Expect(svc.Commit(ctx, other, second.ID, nil)).To(Succeed())
			}, strings.NewReader(file(100, late)))
			Expect(svc.Upload(ctx, node, t.ID, body)).To(MatchError(cluster.ErrExpired))
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrExpired))

			Expect(rows()).To(HaveLen(1))
			Expect(objects.entries()).To(HaveLen(1))
			grant(svc, node, model, user1)
			r, _, err := svc.Open(ctx, node, second.ID)
			Expect(err).NotTo(HaveOccurred())
			b, err := io.ReadAll(r)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(b)).To(Equal(file(100, theirs)))
		})

		It("leaves no object when the sweep dropped its ticket", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, late, 0))
			Expect(err).NotTo(HaveOccurred())
			body := readFunc(func() {
				clock = clock.Add(2 * time.Hour)
				Expect(svc.Sweep(ctx)).To(Succeed())
			}, strings.NewReader(file(100, late)))
			Expect(svc.Upload(ctx, node, t.ID, body)).To(MatchError(cluster.ErrExpired))
			Expect(rows()).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())
		})

		It("does not start on an old ticket", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, late, 0))
			Expect(err).NotTo(HaveOccurred())
			clock = clock.Add(cluster.URLTTL)
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(100, late)))).To(MatchError(cluster.ErrExpired))
			Expect(objects.entries()).To(BeEmpty())
		})

		It("runs once at a time, and again after a failure", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader("short"))).To(MatchError(cluster.ErrMismatch))
			Expect(svc.Upload(ctx, node, t.ID, readFunc(func() {
				Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(100, "state")))).To(MatchError(cluster.ErrBusy))
			}, strings.NewReader(file(100, "state"))))).To(Succeed())
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(Succeed())
		})

		It("over a presigned URL cannot replace an entry either, and is cleared", func() {
			s3 := frontend("fe-1", s3Store{objects})
			t, err := ticket(s3, node, ref(model, compat, user1, 100, late, 0))
			Expect(err).NotTo(HaveOccurred())
			second := takeOver(s3)
			Expect(second.URL).NotTo(Equal(t.URL))
			objects.set(keyOf(second.URL), []byte(file(100, theirs)), clock)
			Expect(s3.Commit(ctx, other, second.ID, nil)).To(Succeed())
			objects.set(keyOf(t.URL), []byte(file(100, late)), clock)

			clock = clock.Add(2 * time.Hour)
			Expect(s3.Sweep(ctx)).To(Succeed())
			Expect(objects.entries()).To(ConsistOf(keyOf(second.URL)))
			Expect(rows()).To(HaveLen(1))
			// Later than its row: only the list of the objects shows it.
			objects.set(keyOf(t.URL), []byte(file(100, late)), clock)
			clock = clock.Add(2 * time.Hour)
			Expect(s3.Sweep(ctx)).To(Succeed())
			Expect(objects.entries()).To(ConsistOf(keyOf(second.URL)))
		})
	})

	Describe("the uploads in flight", func() {
		const third = "node-c"
		request := func(s *cluster.Service, id string, n int) error {
			_, err := ticket(s, id, ref(model, compat, user1, n, mib(n), 0))
			return err
		}

		It("take no more than half of the cap from one node, and all of it from all", func() {
			settings.ClusterMaxSizeMiB = 4
			synced(third)
			routed(third, model, user1)
			Expect(request(svc, node, 1)).To(Succeed())
			Expect(request(svc, node, 2)).To(Succeed())
			Expect(request(svc, node, 3)).To(MatchError(cluster.ErrBusy))
			Expect(rows()).To(HaveLen(2), "a refused ticket leaves nothing")
			Expect(request(svc, other, 4)).To(Succeed(), "another node goes on")
			Expect(request(svc, other, 5)).To(Succeed())
			Expect(request(svc, third, 6)).To(MatchError(cluster.ErrBusy))

			first := rows()[0]
			Expect(svc.Upload(ctx, node, first.ID, strings.NewReader(file(1, mib(1))))).To(Succeed())
			Expect(svc.Commit(ctx, node, first.ID, nil)).To(Succeed())
			Expect(request(svc, node, 3)).To(Succeed(), "a finished upload makes room")
		})

		It("are few for one node", func() {
			var refused int
			for n := 1; n <= 40; n++ {
				if _, err := ticket(svc, node, ref(model, compat, user1, n, "s", 0)); err != nil {
					Expect(err).To(MatchError(cluster.ErrBusy))
					refused++
				}
			}
			Expect(refused).To(Equal(8))
			clock = clock.Add(2 * time.Hour)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(request(svc, node, 41)).To(Succeed())
		})

		It("must fit on the disk of the frontend", func() {
			settings.ClusterMaxSizeMiB = 100
			small := frontend("fe-1", diskStore{objects, 3 << 19})
			Expect(request(small, node, 1)).To(Succeed())
			Expect(request(small, other, 2)).To(MatchError(cluster.ErrBusy))
		})

		It("count once when a node asks again for the same bytes over S3", func() {
			settings.ClusterMaxSizeMiB = 4
			s3 := frontend("fe-1", s3Store{objects})
			r := ref(model, compat, user1, 1, mib(1), 0)
			t, err := ticket(s3, node, r)
			Expect(err).NotTo(HaveOccurred())
			for range 5 {
				again, err := ticket(s3, node, r)
				Expect(err).NotTo(HaveOccurred())
				Expect(again.URL).To(Equal(t.URL))
			}
		})
	})

	Describe("the last use of an entry", func() {
		var at time.Duration
		age := func() time.Duration {
			GinkgoHelper()
			got, err := svc.Candidates(ctx, model, user1, 1)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(1))
			return time.Duration(got[0].AgeMs) * time.Millisecond
		}
		touch := func(id string) {
			GinkgoHelper()
			at -= 10 * time.Second
			Expect(svc.Touch(ctx, id, []workerctl.PromptCacheEntryRef{ref(model, compat, user1, 100, "state", at)})).To(Succeed())
		}
		BeforeEach(func() {
			at = time.Minute
			put(model, compat, user1, 100, "state", at)
		})

		It("moves only for a node that has the entry", func() {
			touch(other)
			Expect(age()).To(Equal(time.Minute), "it neither wrote nor pulled the entry")
			touch(node)
			Expect(age()).To(Equal(at), "the node that wrote it")

			grant(svc, other, model, user1)
			clock = clock.Add(cluster.URLTTL)
			Expect(svc.Sweep(ctx)).To(Succeed())
			routed(other, model, user1) // the request that uses it
			touch(other)
			Expect(age()).To(Equal(at), "a node that pulled it, long after the pull")
		})

		It("moves for a node that computed the same entry, which may not read the one of the store", func() {
			_, err := ticket(svc, other, ref(model, compat, user1, 100, "state", time.Minute))
			Expect(err).NotTo(HaveOccurred())
			touch(other)
			Expect(age()).To(Equal(at))
			Expect(open(svc, other, rows()[0].ID)).To(MatchError(cluster.ErrNotFound))
		})

		It("does not move past the last request of the user on the node", func() {
			clock = clock.Add(3 * time.Hour)
			touch(node)
			Expect(age()).To(BeNumerically(">=", 2*time.Hour+30*time.Minute))
			before := age()
			clock = clock.Add(cluster.RouteTTL)
			touch(node)
			Expect(age()).To(Equal(before + cluster.RouteTTL))
		})
	})

	Describe("a node that no request of a user was sent to", func() {
		const user3 = "ffffffffffffffff"

		It("cannot plant an entry for that user, on any frontend", func() {
			live = []string{"fe-1", "fe-2"}
			second := frontend("fe-2", objects)
			Expect(second.CheckStore(ctx)).To(Succeed())
			r := ref(model, compat, user3, 100, "forged", 0)
			for _, s := range []*cluster.Service{svc, second} {
				_, err := ticket(s, node, r)
				Expect(err).To(MatchError(cluster.ErrNotRouted))
			}
			Expect(rows()).To(BeEmpty())

			routed(other, model, user3)
			routed(node, model2, user3)
			_, err := ticket(second, node, r)
			Expect(err).To(MatchError(cluster.ErrNotRouted), "the route of another node, and of another model")
			_, err = ticket(second, other, r)
			Expect(err).NotTo(HaveOccurred())
		})

		It("learns nothing about the entries of that user", func() {
			routed(other, model, user3)
			t, err := ticket(svc, other, ref(model, compat, user3, 100, "state", 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, other, t.ID, strings.NewReader(file(100, "state")))).To(Succeed())
			Expect(svc.Commit(ctx, other, t.ID, nil)).To(Succeed())
			for _, n := range []int{100, 200} { // the same entry, and one with an older one
				got, err := ticket(svc, node, ref(model, compat, user3, n, "state", 0))
				Expect(err).To(MatchError(cluster.ErrNotRouted))
				Expect(got).To(Equal(workerctl.PromptCacheTicketReply{}))
			}
		})

		It("may upload for a day after the last request, and not after a purge", func() {
			r := ref(model, compat, user3, 100, "state", 0)
			routed(node, model, user3)
			clock = clock.Add(cluster.RouteTTL / 2)
			routed(node, model, user3)
			clock = clock.Add(cluster.RouteTTL - time.Second)
			_, err := ticket(svc, node, r)
			Expect(err).NotTo(HaveOccurred(), "a backlog can take hours")
			clock = clock.Add(time.Second)
			_, err = ticket(svc, node, r)
			Expect(err).To(MatchError(cluster.ErrNotRouted))
			Expect(svc.Sweep(ctx)).To(Succeed())
			var n int64
			Expect(db.Model(&cluster.Route{}).Count(&n).Error).To(Succeed())
			Expect(n).To(BeZero())

			for _, sc := range []promptcachesvc.Scope{{All: true}, {Model16: model}, {NSIDs: []string{user3}}} {
				routed(node, model, user3)
				_, err = svc.Purge(ctx, sc)
				Expect(err).NotTo(HaveOccurred())
				_, err = ticket(svc, node, r)
				Expect(err).To(MatchError(cluster.ErrNotRouted))
			}
		})

		It("is not recorded while the switch is off", func() {
			settings.Cluster = false
			routed(node, model, user3)
			settings.Cluster = true
			_, err := ticket(svc, node, ref(model, compat, user3, 100, "state", 0))
			Expect(err).To(MatchError(cluster.ErrNotRouted))
		})
	})

	Describe("the claims of a worker", func() {
		It("cannot make an entry younger than the last request", func() {
			clock = clock.Add(3 * time.Hour)
			put(model, compat, user1, 100, "state", 0)
			got, err := svc.Candidates(ctx, model, user1, 1)
			Expect(err).NotTo(HaveOccurred())
			Expect(got[0].AgeMs).To(BeNumerically(">=", (2*time.Hour + 30*time.Minute).Milliseconds()))
			_, err = ticket(svc, node, ref(model, compat, user1, 100, "state", 0)) // the store has it
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Candidates(ctx, model, user1, 1)).To(Equal(got))
		})

		DescribeTable("about the prompt must match the file", func(change func(*workerctl.PromptCacheEntryRef), body string) {
			r := ref(model, compat, user1, 100, "state", 0)
			sum := sha256.Sum256([]byte(body))
			r.Size, r.SHA256 = int64(len(body)), hex.EncodeToString(sum[:])
			change(&r)
			t, err := ticket(svc, node, r)
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(body))).To(Succeed())
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrMismatch))
			Expect(names(model, user1)).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())
		},
			Entry("in its token count", func(r *workerctl.PromptCacheEntryRef) { r.NTokens = 101 }, file(100, "state")),
			Entry("in its name", func(r *workerctl.PromptCacheEntryRef) { r.Name = fileName(compat, user1, 99) }, file(100, "state")),
			Entry("which must be a cache file", func(*workerctl.PromptCacheEntryRef) {}, strings.Repeat("junk", 500)),
		)

		It("cannot count more tokens than the bytes hold", func() {
			r := ref(model, compat, user1, 100, "state", 0)
			r.NTokens = r.Size / 4
			_, err := ticket(svc, node, r)
			Expect(err).To(MatchError(cluster.ErrBadEntry))
		})

		It("cannot delete an entry that the new one does not extend", func() {
			diverged := strings.Replace(fileName(compat, user1, 50), pc.PrefixHash32(tokens(50)), strings.Repeat("0", 32), 1)
			put(model, compat, user1, 100, "a", time.Minute)
			Expect(db.Model(&cluster.Entry{}).Where("name = ?", fileName(compat, user1, 100)).Update("name", diverged).Error).To(Succeed())
			put(model, compat, user1, 200, "b", 0, diverged)
			Expect(names(model, user1)).To(ConsistOf(diverged, fileName(compat, user1, 200)))
		})
	})

	Describe("the purge guard", func() {
		It("gives no ticket to a node that is behind", func() {
			r := ref(model, compat, user1, 100, "state", 0)
			_, err := svc.Ticket(ctx, node, workerctl.PromptCacheTicketRequest{Incarnation: "restarted", Entry: r})
			Expect(err).To(MatchError(cluster.ErrPurgesPending))
			_, err = ticket(svc, "node-unknown", r)
			Expect(err).To(MatchError(cluster.ErrPurgesPending))

			purge(promptcachesvc.Scope{Model16: model2}, clock.Add(-40*24*time.Hour))
			_, err = ticket(svc, node, r)
			Expect(err).To(MatchError(cluster.ErrPurgesPending))

			// The log drops the purge: the node owes a full one.
			_, err = ledger.Prune(ctx, clock.Add(-30*24*time.Hour))
			Expect(err).NotTo(HaveOccurred())
			_, err = ticket(svc, node, r)
			Expect(err).To(MatchError(cluster.ErrPurgesPending))
		})

		DescribeTable("refuses what was last used before a purge that covers it",
			func(s promptcachesvc.Scope) {
				purge(s, clock.Add(-5*time.Minute))
				synced(node)
				_, err := ticket(svc, node, ref(model, compat, user1, 100, "state", 10*time.Minute))
				Expect(err).To(MatchError(cluster.ErrPurged))
				_, err = ticket(svc, node, ref(model, compat, user1, 100, "state", time.Minute))
				Expect(err).NotTo(HaveOccurred())
				_, err = ticket(svc, node, ref(model2, compat, user2, 100, "state", 10*time.Minute))
				if s.All {
					Expect(err).To(MatchError(cluster.ErrPurged))
				} else {
					Expect(err).NotTo(HaveOccurred())
				}
			},
			Entry("of everything", promptcachesvc.Scope{All: true}),
			Entry("of its model", promptcachesvc.Scope{Model16: model}),
			Entry("of its namespace", promptcachesvc.Scope{NSIDs: []string{"eeeeeeeeeeeeeeee", user1}}),
		)

		It("finds a purge behind the first page of the log", func() {
			purge(promptcachesvc.Scope{Model16: model}, clock)
			for range 300 {
				purge(promptcachesvc.Scope{Model16: model2}, clock)
			}
			synced(node)
			_, err := ticket(svc, node, ref(model, compat, user1, 100, "state", time.Minute))
			Expect(err).To(MatchError(cluster.ErrPurged))
		})

		DescribeTable("leaves nothing of an entry that a purge meets",
			func(uploadFirst bool) {
				sc := promptcachesvc.Scope{NSIDs: []string{user1}}
				t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", time.Minute))
				Expect(err).NotTo(HaveOccurred())
				if uploadFirst {
					Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(100, "state")))).To(Succeed())
				}
				purge(sc, clock)
				_, err = svc.Purge(ctx, sc)
				Expect(err).NotTo(HaveOccurred())
				Expect(objects.entries()).To(BeEmpty())
				if !uploadFirst {
					// The URL of the ticket still works on an S3 store.
					objects.set(objectOf(t.ID), []byte(file(100, "state")), clock)
				}
				Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrPurged))
				Expect(rows()).To(BeEmpty())
				Expect(objects.entries()).To(BeEmpty())
			},
			Entry("after the upload", true),
			Entry("during the upload", false),
		)

		It("refuses the commit when only the log entry of the purge is there", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(100, "state")))).To(Succeed())
			purge(promptcachesvc.Scope{All: true}, clock)
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(MatchError(cluster.ErrPurged))
			Expect(rows()).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())
		})

		It("drops bytes that arrive while a purge runs", func() {
			t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", time.Minute))
			Expect(err).NotTo(HaveOccurred())
			body := readFunc(func() {
				purge(promptcachesvc.Scope{All: true}, clock)
				_, err := svc.Purge(ctx, promptcachesvc.Scope{All: true})
				Expect(err).NotTo(HaveOccurred())
			}, strings.NewReader(file(100, "state")))
			Expect(svc.Upload(ctx, node, t.ID, body)).To(MatchError(cluster.ErrPurged))
			Expect(objects.entries()).To(BeEmpty())
			Expect(rows()).To(BeEmpty())
		})

		It("deletes a committed entry, and leaves the other namespaces", func() {
			put(model, compat, user1, 100, "one", time.Minute)
			put(model2, compat, user1, 100, "two", time.Minute)
			put(model, compat, user2, 100, "three", time.Minute)
			settings.Cluster = false // a purge covers a store that is no longer used
			res, err := svc.Purge(ctx, promptcachesvc.Scope{NSIDs: []string{user1}})
			Expect(err).NotTo(HaveOccurred())
			Expect(res).To(Equal(pc.Result{Files: 2, Bytes: int64(len(file(100, "one")) + len(file(100, "two")))}))
			Expect(rows()).To(HaveLen(1))
			Expect(rows()[0].NSID).To(Equal(user2))
			Expect(objects.entries()).To(HaveLen(1))
			_, err = svc.Purge(ctx, promptcachesvc.Scope{})
			Expect(err).To(MatchError(promptcachesvc.ErrNoScope))
		})

		It("hides an entry whose object cannot be deleted, and tries again", func() {
			t := put(model, compat, user1, 100, "state", time.Minute)
			grant(svc, node, model, user1)
			objects.failDeletes(errors.New("store down"))
			_, err := svc.Purge(ctx, promptcachesvc.Scope{Model16: model})
			Expect(err).To(MatchError(ContainSubstring("store down")))
			Expect(names(model, user1)).To(BeEmpty())
			_, _, err = svc.Open(ctx, node, t.ID)
			Expect(err).To(MatchError(cluster.ErrNotFound))

			objects.failDeletes(nil)
			clock = clock.Add(2 * time.Hour)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(rows()).To(BeEmpty())
			Expect(objects.entries()).To(BeEmpty())
		})
	})

	Describe("a grant", func() {
		It("lets only its node read only its entries, through any frontend", func() {
			live = []string{"fe-1", "fe-2"}
			second := frontend("fe-2", objects)
			Expect(second.CheckStore(ctx)).To(Succeed())
			one := put(model, compat, user1, 1, "one", 0)
			two := put(model, compat, user2, 2, "two", 0)
			Expect(open(svc, node, one.ID)).To(MatchError(cluster.ErrNotFound), "its writer has no grant")
			Expect(grant(svc, node, model, user1)).To(HaveLen(1))
			Expect(open(second, node, one.ID)).To(Succeed())
			Expect(open(svc, node, two.ID)).To(MatchError(cluster.ErrNotFound), "an entry it was not asked to pull")
			Expect(open(svc, other, one.ID)).To(MatchError(cluster.ErrNotFound), "the grant of another node")
			Expect(open(second, other, one.ID)).To(MatchError(cluster.ErrNotFound))
			_, err := svc.Grant(ctx, "", nil)
			Expect(err).To(HaveOccurred())
		})

		It("expires, and a new pull renews it", func() {
			t := put(model, compat, user1, 1, "one", 0)
			grant(svc, node, model, user1)
			clock = clock.Add(cluster.URLTTL - time.Second)
			Expect(open(svc, node, t.ID)).To(Succeed())
			clock = clock.Add(time.Second)
			Expect(open(svc, node, t.ID)).To(MatchError(cluster.ErrNotFound))
			grant(svc, node, model, user1)
			Expect(open(svc, node, t.ID)).To(Succeed())

			clock = clock.Add(cluster.URLTTL)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(open(svc, node, t.ID)).To(MatchError(cluster.ErrNotFound))
			Expect(objects.Delete(ctx, objectOf(t.ID))).To(Succeed())
			Expect(svc.Sweep(ctx)).To(Succeed()) // drops the entry without its object
			Expect(svc.Sweep(ctx)).To(Succeed())
			var n int64
			Expect(db.Model(&cluster.Grant{}).Count(&n).Error).To(Succeed())
			Expect(n).To(BeZero())
		})

		It("does not outlive the entry", func() {
			settings.TTL = time.Hour
			t := put(model, compat, user1, 1, "one", 50*time.Minute)
			refs := grant(svc, node, model, user1)
			Expect(open(svc, node, t.ID)).To(Succeed())
			clock = clock.Add(11 * time.Minute)
			Expect(open(svc, node, t.ID)).To(MatchError(cluster.ErrNotFound), "past the time to live")
			Expect(svc.Grant(ctx, node, refs)).To(BeEmpty())
		})

		It("is worth nothing once a purge is in the log, and after it", func() {
			t := put(model, compat, user1, 1, "one", time.Minute)
			refs := grant(svc, node, model, user1)
			sc := promptcachesvc.Scope{NSIDs: []string{user1}}
			purge(sc, clock)
			Expect(open(svc, node, t.ID)).To(MatchError(cluster.ErrNotFound), "the rows are not marked yet")
			Expect(svc.Grant(ctx, node, refs)).To(BeEmpty())
			_, err := svc.Purge(ctx, sc)
			Expect(err).NotTo(HaveOccurred())
			Expect(open(svc, node, t.ID)).To(MatchError(cluster.ErrNotFound))
			Expect(svc.Grant(ctx, node, refs)).To(BeEmpty())
		})

		It("is for the entry that Candidates gave, not for another upload of its key", func() {
			put(model, compat, user1, 1, "one", 0)
			refs, err := svc.Candidates(ctx, model, user1, 16)
			Expect(err).NotTo(HaveOccurred())
			refs = append(refs, refs[0], workerctl.PromptCacheEntryRef{Name: "../x"})
			Expect(svc.Grant(ctx, node, refs)).To(HaveLen(1))
			refs[0].SHA256 = strings.Repeat("0", 64)
			Expect(svc.Grant(ctx, node, refs[:1])).To(BeEmpty())
		})
	})

	Describe("the sweep", func() {
		It("deletes by time to live, then quota, then last use", func() {
			put(model, compat, user1, 1, mib(1), 8*24*time.Hour) // expired, and not offered before the sweep
			put(model, compat, user1, 2, mib(2), 5*time.Hour)    // over the quota of user 1
			put(model, compat, user1, 3, mib(3), 1*time.Hour)
			put(model, compat, user1, 4, mib(4), 2*time.Hour)
			put(model, compat, user2, 5, mib(5), 6*time.Hour) // the least recently used
			put(model, compat, user2, 6, mib(6), 3*time.Hour)
			Expect(names(model, user1)).NotTo(ContainElement(fileName(compat, user1, 1)))

			settings.ClusterUserQuotaMiB, settings.ClusterMaxSizeMiB = 2, 3
			Expect(svc.Sweep(ctx)).To(Succeed())
			var gone []string
			for _, k := range objects.deletions() {
				gone = append(gone, k[strings.LastIndex(k, "/")+1:strings.LastIndex(k, ".")])
			}
			Expect(gone).To(Equal([]string{fileName(compat, user1, 1), fileName(compat, user1, 2), fileName(compat, user2, 5)}))
			u, err := svc.Usage(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(u).To(Equal(cluster.StoreUsage{
				Kind: cluster.KindFrontend, Files: 3, Bytes: 3 << 20, MaxBytes: 3 << 20,
				Namespaces: map[string]pc.Usage{user1: {Files: 2, Bytes: 2 << 20}, user2: {Files: 1, Bytes: 1 << 20}},
			}))
		})

		It("keeps to the time to live that a model sets", func() {
			svc.ModelTTLs = func() map[string]time.Duration { return map[string]time.Duration{model: time.Hour} }
			put(model, compat, user1, 1, "a", 2*time.Hour)
			put(model2, compat, user1, 1, "b", 2*time.Hour)
			Expect(names(model, user1)).To(BeEmpty())
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(rows()).To(HaveLen(1))
			Expect(rows()[0].Model16).To(Equal(model2))
		})

		It("shrinks a store that a commit takes over its cap", func() {
			settings.ClusterMaxSizeMiB = 2
			put(model, compat, user1, 1, mib(1), 3*time.Hour)
			put(model, compat, user1, 2, mib(2), 2*time.Hour)
			put(model, compat, user1, 3, mib(3), time.Hour)
			Expect(names(model, user1)).To(Equal([]string{fileName(compat, user1, 3), fileName(compat, user1, 2)}))
		})

		It("removes abandoned uploads, orphans and rows without an object, and nothing else", func() {
			lost := put(model, compat, user1, 1, "lost", 0)
			kept := put(model, compat, user1, 2, "kept", 0)
			t, err := ticket(svc, node, ref(model, compat, user1, 3, "half", 0))
			Expect(err).NotTo(HaveOccurred())
			Expect(svc.Upload(ctx, node, t.ID, strings.NewReader(file(3, "half")))).To(Succeed())
			Expect(objects.Delete(ctx, objectOf(lost.ID))).To(Succeed())
			objects.set("prompt-cache/old", nil, clock.Add(-time.Hour))
			objects.set("prompt-cache/young", nil, clock.Add(30*time.Minute))
			objects.set("models/old", nil, clock.Add(-1000*time.Hour))

			clock = clock.Add(59 * time.Minute)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(rows()).To(HaveLen(2), "the upload is still young")
			Expect(rows()[0].ID).NotTo(Equal(lost.ID))
			clock = clock.Add(2 * time.Minute)
			Expect(svc.Sweep(ctx)).To(Succeed())
			Expect(rows()).To(HaveLen(1))
			Expect(objects.keys()).To(ConsistOf("models/old", "prompt-cache/.store-id", "prompt-cache/young",
				objectOf(kept.ID)))
		})

		It("runs on one of two frontends", func() {
			second := frontend("fe-2", objects)
			put(model, compat, user1, 1, "old", 8*24*time.Hour)
			_, err := advisorylock.TryWithLockCtx(ctx, db, advisorylock.KeyPromptCacheStore, func() error {
				Expect(svc.Sweep(ctx)).To(Succeed())
				Expect(second.Sweep(ctx)).To(Succeed())
				Expect(rows()).To(HaveLen(1), "a sweep is running elsewhere")
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			var wg sync.WaitGroup
			for _, s := range []*cluster.Service{svc, second} {
				wg.Go(func() {
					defer GinkgoRecover()
					Expect(s.Sweep(ctx)).To(Succeed())
				})
			}
			wg.Wait()
			Expect(rows()).To(BeEmpty())
			Expect(objects.deletions()).To(HaveLen(1))
		})
	})

	Describe("two frontends", func() {
		It("serve one upload together, and a purge through one holds on both", func() {
			live = []string{"fe-1", "fe-2"}
			second := frontend("fe-2", objects)
			Expect(second.CheckStore(ctx)).To(Succeed())
			t, err := ticket(svc, node, ref(model, compat, user1, 100, "state", time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(second.Upload(ctx, node, t.ID, strings.NewReader(file(100, "state")))).To(Succeed())
			Expect(svc.Commit(ctx, node, t.ID, nil)).To(Succeed())
			Expect(second.Candidates(ctx, model, user1, 16)).To(HaveLen(1))

			_, err = second.Purge(ctx, promptcachesvc.Scope{All: true})
			Expect(err).NotTo(HaveOccurred())
			Expect(names(model, user1)).To(BeEmpty())
		})

		It("need one common store", func() {
			live = []string{"fe-1", "fe-2"}
			Expect(svc.OffReason(ctx)).To(Equal(cluster.OffNoCommonStore), "fe-2 has not checked yet")
			_, err := ticket(svc, node, ref(model, compat, user1, 1, "state", 0))
			Expect(err).To(MatchError(cluster.ErrOff))

			Expect(frontend("fe-2", newStore()).CheckStore(ctx)).To(Succeed())
			Expect(svc.OffReason(ctx)).To(Equal(cluster.OffNoCommonStore), "another data path")

			second := frontend("fe-2", objects)
			Expect(second.CheckStore(ctx)).To(Succeed())
			Expect(svc.OffReason(ctx)).To(BeEmpty())
			Expect(second.OffReason(ctx)).To(BeEmpty())

			settings.DiskDisabled = true
			Expect(svc.OffReason(ctx)).To(Equal(cluster.OffDiskCache))
		})

		It("leaves rows and orphans alone while the stores differ", func() {
			put(model, compat, user1, 1, "state", 0)
			live = []string{"fe-1", "fe-2"}
			second := frontend("fe-2", newStore())
			Expect(second.CheckStore(ctx)).To(Succeed())
			Expect(second.Sweep(ctx)).To(Succeed())
			Expect(rows()).To(HaveLen(1))
		})
	})

	It("sizes the store of a frontend by its disk", func() {
		dir, err := storage.NewFilesystemStore(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		u, err := frontend("fe-1", dir).Usage(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(u.MaxBytes).To(And(BeNumerically(">", 0), BeNumerically("<=", config.DefaultPromptCacheMaxBytes)))
	})
}

// readFunc runs before the first read of r.
func readFunc(before func(), r io.Reader) io.Reader {
	return io.MultiReader(&hook{fn: before}, r)
}

type hook struct{ fn func() }

func (h *hook) Read([]byte) (int, error) {
	h.fn()
	return 0, io.EOF
}

var _ = Describe("The central store", func() {
	Describe("on SQLite", func() {
		storeSpecs(func() *gorm.DB {
			db, err := sqlitedb.Open(GinkgoT().TempDir()+"/index.db", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() {
				if raw, err := db.DB(); err == nil {
					_ = raw.Close()
				}
			})
			return db
		})
	})

	// The PostgreSQL run needs a database that tests may wipe. Set
	// LOCALAI_TEST_POSTGRES_URL to enable it. Without it, one spec skips.
	Describe("on PostgreSQL", func() {
		url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		if url == "" {
			It("needs LOCALAI_TEST_POSTGRES_URL", func() {
				Skip("LOCALAI_TEST_POSTGRES_URL is not set")
			})
			return
		}
		storeSpecs(func() *gorm.DB { return testutil.OpenPostgresSchema(url, "prompt_cache_cluster") })
	})
})
