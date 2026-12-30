package advisorylock

import (
	"context"
	"runtime"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/testutil"
	"gorm.io/gorm"
)

// A lock holds a connection while its caller waits and while fn runs, and fn
// usually queries the same database. With a limited pool the callers must not
// take the connection that the holder still needs.
var _ = Describe("Blocking locks on a limited pool", func() {
	const callers = 40

	var db *gorm.DB

	BeforeEach(func() {
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			Skip("testcontainers requires Docker, not available on macOS and Windows CI")
		}
		var dsn string
		db, dsn = testutil.SetupTestDBWithDSN()
		if dsn == "" {
			Skip("needs PostgreSQL")
		}
		pool, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		pool.SetMaxOpenConns(4)
		locks, err := openDB(dsn).DB()
		Expect(err).ToNot(HaveOccurred())
		locks.SetMaxOpenConns(2)
		Expect(UseLockPool(db, locks)).To(Succeed())
	})

	query := func(ctx context.Context) error {
		return db.WithContext(ctx).Exec("SELECT 1").Error
	}

	// all runs fn once per caller at the same time and returns the errors.
	all := func(fn func(ctx context.Context, i int) error) []error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Go(func() { errs[i] = fn(ctx, i) })
		}
		wg.Wait()
		return errs
	}

	It("lets the holder query when many callers want one lock", func() {
		Expect(all(func(ctx context.Context, _ int) error {
			return WithLockCtx(ctx, db, 801, func() error { return query(ctx) })
		})).To(HaveEach(BeNil()))
	})

	It("lets the holders query when many callers want a lock each", func() {
		Expect(all(func(ctx context.Context, i int) error {
			return WithLockCtx(ctx, db, 900+int64(i), func() error { return query(ctx) })
		})).To(HaveEach(BeNil()))
	})

	It("lets a holder take a second lock while many callers want both", func() {
		Expect(all(func(ctx context.Context, i int) error {
			inner := func() error {
				return WithLockCtx(ctx, db, 803, func() error { return query(ctx) })
			}
			if i%2 == 0 {
				return inner()
			}
			return WithLockCtx(ctx, db, 802, inner)
		})).To(HaveEach(BeNil()))
	})

	It("keeps nothing of a lock that nobody wants any more", func() {
		ctx, cancel := context.WithCancel(context.Background())
		Expect(WithLockCtx(ctx, db, 804, func() error {
			waiting := make(chan error, 1)
			go func() { waiting <- WithLockCtx(ctx, db, 804, func() error { return nil }) }()
			Consistently(waiting, 100*time.Millisecond).ShouldNot(Receive())
			cancel()
			Eventually(waiting).Should(Receive(MatchError(context.Canceled)))
			return nil
		})).To(Succeed())
		gatesMu.Lock()
		defer gatesMu.Unlock()
		Expect(gates).To(BeEmpty())
	})
})
