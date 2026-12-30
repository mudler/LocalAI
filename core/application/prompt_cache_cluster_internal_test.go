package application

import (
	"context"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	pccluster "github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("the switch of the prompt cache cluster copy", func() {
	var (
		ctx  context.Context
		app  *Application
		live []string
	)
	on, off := true, false
	turnOn := config.RuntimeSettings{PromptCacheCluster: &on}

	BeforeEach(func() {
		c, cancel := context.WithCancel(context.Background())
		ctx, live = c, []string{"f1"}
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		raw, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(raw.Close)
		DeferCleanup(cancel)
		ledger, err := promptcachesvc.NewDBLedger(db)
		Expect(err).ToNot(HaveOccurred())
		objects, err := storage.NewFilesystemStore(GinkgoT().TempDir())
		Expect(err).ToNot(HaveOccurred())
		app = &Application{applicationConfig: &config.ApplicationConfig{PromptCache: config.DefaultPromptCacheConfig()}, distributed: &DistributedServices{}}
		store, err := pccluster.New(pccluster.Service{
			DB: db, Objects: objects, Ledger: ledger, InstanceID: "f1",
			Settings: func() config.PromptCacheConfig { return app.applicationConfig.PromptCache },
			Live:     func(context.Context) ([]string, error) { return live, nil },
		})
		Expect(err).ToNot(HaveOccurred())
		app.promptCacheStore = store
		app.promptCacheRunner = pccluster.NewRunner(store, testutil.NewFakeBus(), time.Hour)
	})

	It("turns on when every frontend shows the same store", func() {
		Expect(app.CheckPromptCacheCluster(ctx, turnOn)).To(Succeed())
	})

	It("looks at the disk cache as the same save sets it", func() {
		app.applicationConfig.PromptCache.DiskDisabled = true
		Expect(app.CheckPromptCacheCluster(ctx, turnOn)).To(MatchError(ContainSubstring("disk_cache_off")))
		Expect(app.CheckPromptCacheCluster(ctx, config.RuntimeSettings{PromptCacheCluster: &on, PromptCacheDisk: &on})).To(Succeed())
		app.applicationConfig.PromptCache.DiskDisabled = false
		Expect(app.CheckPromptCacheCluster(ctx, config.RuntimeSettings{PromptCacheCluster: &on, PromptCacheDisk: &off})).To(MatchError(ContainSubstring("disk_cache_off")))
	})

	It("shows a cause that comes later in the status, without touching the setting", func() {
		Expect(app.CheckPromptCacheCluster(ctx, turnOn)).To(Succeed())
		Expect(promptCacheClusterStatus(ctx, app.promptCacheStore)).To(Equal(&promptcachesvc.ClusterStatus{}), "off is no fault")
		app.applicationConfig.PromptCache.Cluster = true
		st := promptCacheClusterStatus(ctx, app.promptCacheStore)
		Expect(st.Enabled).To(BeTrue())
		Expect(st.Store.Kind).To(Equal(pccluster.KindFrontend))

		live = []string{"f1", "f2"} // one that never showed its store
		st = promptCacheClusterStatus(ctx, app.promptCacheStore)
		Expect(st.Enabled).To(BeFalse())
		Expect(st.OffReason).To(Equal(pccluster.OffNoCommonStore))
		app.applicationConfig.PromptCache.DiskDisabled = true
		Expect(promptCacheClusterStatus(ctx, app.promptCacheStore).OffReason).To(Equal(pccluster.OffDiskCache))
	})

	It("is not checked outside distributed mode", func() {
		app.distributed = nil
		app.promptCacheRunner = nil
		Expect(app.CheckPromptCacheCluster(ctx, turnOn)).To(Succeed())
	})
})
