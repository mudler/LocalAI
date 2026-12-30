package cluster_test

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("The background work of the store on two frontends", func() {
	var (
		ctx    context.Context
		db     *gorm.DB
		ledger *promptcachesvc.DBLedger
		bus    *testutil.FakeBus
		mu     sync.Mutex
		on     bool
	)

	newStore := func() *memStore {
		return &memStore{data: map[string][]byte{}, modified: map[string]time.Time{}, now: time.Now}
	}
	frontend := func(id string, o storage.ObjectStore) *cluster.Runner {
		GinkgoHelper()
		s, err := cluster.New(cluster.Service{
			DB: db, Objects: o, Ledger: ledger, InstanceID: id,
			Settings: func() config.PromptCacheConfig {
				mu.Lock()
				defer mu.Unlock()
				c := config.DefaultPromptCacheConfig()
				c.Cluster = on
				return c
			},
			Live: func(context.Context) ([]string, error) { return []string{"f1", "f2"}, nil },
		})
		Expect(err).NotTo(HaveOccurred())
		r := cluster.NewRunner(s, bus, time.Hour)
		Expect(r.Start(ctx)).To(Succeed())
		return r
	}
	checks := func() int64 {
		GinkgoHelper()
		var n int64
		Expect(db.Model(&cluster.StoreCheck{}).Count(&n).Error).To(Succeed())
		return n
	}

	BeforeEach(func() {
		c, cancel := context.WithCancel(context.Background())
		ctx, on = c, false
		var err error
		db, err = sqlitedb.Open(GinkgoT().TempDir()+"/index.db", &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		raw, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(raw.Close)
		DeferCleanup(cancel)
		ledger, err = promptcachesvc.NewDBLedger(db)
		Expect(err).NotTo(HaveOccurred())
		bus = testutil.NewFakeBus()
	})

	It("writes nothing while the copy is off, and proves the common store when asked", func() {
		shared := newStore()
		a, b := frontend("f1", shared), frontend("f2", shared)
		b.Kick()
		Consistently(checks, 300*time.Millisecond).Should(BeZero())
		Expect(shared.keys()).To(BeEmpty())

		Expect(a.ConfirmCommonStore(ctx)).To(BeTrue())
		Expect(checks()).To(BeEquivalentTo(2))
	})

	It("does not confirm two stores", func() {
		a := frontend("f1", newStore())
		frontend("f2", newStore())
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		Expect(a.ConfirmCommonStore(short)).To(BeFalse())
	})

	It("does not confirm for a frontend that does not answer", func() {
		a := frontend("f1", newStore())
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		Expect(a.ConfirmCommonStore(short)).To(BeFalse())
	})

	It("records the store of each frontend once the copy is on", func() {
		shared := newStore()
		a, b := frontend("f1", shared), frontend("f2", shared)
		_, known := a.StoredBytes()
		Expect(known).To(BeFalse())
		mu.Lock()
		on = true
		mu.Unlock()
		a.Kick()
		b.Kick()
		Eventually(checks).Should(BeEquivalentTo(2))
		Eventually(func() string { return a.Service.OffReason(ctx) }).Should(BeEmpty())
		Eventually(func() bool { _, ok := a.StoredBytes(); return ok }).Should(BeTrue())
	})
})
