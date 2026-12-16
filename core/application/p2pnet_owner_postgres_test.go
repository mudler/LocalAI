package application

import (
	"context"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/testutil"
)

var _ = Describe("P2P owner record on PostgreSQL", func() {
	It("follows the advisory lock of a shared identity", func() {
		dsn := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		if dsn == "" {
			Skip("LOCALAI_TEST_POSTGRES_URL is not set")
		}
		ctx := context.Background()
		db := testutil.OpenPostgresSchema(dsn, "p2p_owner")
		Expect(migrateP2POwners(ctx, db)).To(Succeed())
		store := newP2POwnerStore(db)
		bus := testutil.NewFakeBus()
		data := GinkgoT().TempDir()
		start := func(instance string) *Application {
			a := newP2PTestApp(string(config.P2PModeConnect), data, nil)
			a.p2p().identityLockDB = func() *gorm.DB { return db }
			a.p2p().identityRetryBase = 50 * time.Millisecond
			a.p2p().cluster.Store(&p2pCluster{self: instance, store: store, bus: bus})
			return a
		}
		holder := func(peer string) string {
			rec, found, err := store.Lookup(ctx, peer)
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			return rec.Instance
		}

		a, b := start("a"), start("b")
		Expect(a.StartP2PNet()).To(Succeed())
		rt, _ := a.p2p().runtime()
		peer := rt.host.ID().String()
		Expect(holder(peer)).To(Equal("a"))
		Expect(b.StartP2PNet()).To(MatchError(errIdentityInUse))
		Expect(a.RestartP2PNet()).To(Succeed())
		Expect(holder(peer)).To(Equal("a"))

		a.StopP2PNet()
		Eventually(func() string { return holder(peer) }, 10*time.Second, 50*time.Millisecond).Should(Equal("b"))
	})
})
