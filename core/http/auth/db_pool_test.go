//go:build auth

package auth_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/testutil"
)

var _ = Describe("InitDB connection pool", func() {
	DescribeTable("leaves a quarter of the connections, at most ten, to the advisory locks",
		func(want int, opts ...auth.Option) {
			_, dsn := testutil.SetupTestDBWithDSN()
			db, err := auth.InitDB(dsn, opts...)
			Expect(err).ToNot(HaveOccurred())
			pool, err := db.DB()
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = advisorylock.CloseLockPool(db); _ = pool.Close() })
			Expect(pool.Stats().MaxOpenConnections).To(Equal(want))
		},
		Entry("by default", auth.DefaultPostgresMaxConns-10),
		Entry("as configured", 6, auth.WithMaxConns(8)),
		Entry("keeping the default below one", auth.DefaultPostgresMaxConns-10, auth.WithMaxConns(0)),
	)

	It("stays within the limit, and every caller ends, when many hold a lock and query", func() {
		const limit, callers = 8, 60
		_, dsn := testutil.SetupTestDBWithDSN()
		db, err := auth.InitDB(dsn, auth.WithMaxConns(limit))
		Expect(err).ToNot(HaveOccurred())
		pool, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = advisorylock.CloseLockPool(db); _ = pool.Close() })

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var failed, most atomic.Int64
		var wg sync.WaitGroup
		for i := range callers {
			wg.Go(func() {
				key := int64(1000 + i%20)
				err := advisorylock.WithLockCtx(ctx, db, key, func() error {
					var n int64
					if err := db.WithContext(ctx).Raw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()").Scan(&n).Error; err != nil {
						return err
					}
					for old := most.Load(); n > old && !most.CompareAndSwap(old, n); old = most.Load() {
					}
					return nil
				})
				if err != nil {
					failed.Add(1)
				}
			})
		}
		wg.Wait()
		Expect(failed.Load()).To(BeZero())
		// One more session is the pool the test itself opened.
		Expect(most.Load()).To(BeNumerically("<=", limit+1))
	})
})
