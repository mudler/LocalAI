//go:build auth

package auth_test

import (
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

var _ = Describe("UserLimit seats", func() {
	var db *gorm.DB

	BeforeEach(func() {
		var err error
		db, err = auth.InitDB(":memory:")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { auth.SetUserLimitSource(nil) })
	})

	addUser := func(provider, status string) {
		id := uuid.New().String()
		Expect(db.Create(&auth.User{ID: id, Email: id + "@example.test", Provider: provider, Subject: id, Role: auth.RoleUser, Status: status}).Error).To(Succeed())
	}
	limit := func(n int) { auth.SetUserLimitSource(func() int { return n }) }

	It("passes under the maximum", func() {
		limit(3)
		addUser(auth.ProviderLocal, auth.StatusActive)
		Expect(auth.CheckUserSeat(db)).To(Succeed())
	})

	It("refuses at and over the maximum", func() {
		limit(2)
		addUser(auth.ProviderLocal, auth.StatusActive)
		addUser(auth.ProviderLocal, auth.StatusActive)
		Expect(auth.CheckUserSeat(db)).To(MatchError(auth.ErrUserLimit))
		addUser(auth.ProviderLocal, auth.StatusActive)
		Expect(auth.CheckUserSeat(db)).To(MatchError(auth.ErrUserLimit))
	})

	It("counts pending users", func() {
		limit(1)
		addUser(auth.ProviderLocal, auth.StatusPending)
		Expect(auth.CheckUserSeat(db)).To(MatchError(auth.ErrUserLimit))
	})

	It("does not count agent-worker users", func() {
		limit(1)
		addUser(auth.ProviderAgentWorker, auth.StatusActive)
		Expect(auth.CheckUserSeat(db)).To(Succeed())
		n, err := auth.CountSeatUsers(db)
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(BeZero())
	})

	It("never refuses without a maximum", func() {
		for range 3 {
			addUser(auth.ProviderLocal, auth.StatusActive)
		}
		Expect(auth.CheckUserSeat(db)).To(Succeed())
		limit(0)
		Expect(auth.CheckUserSeat(db)).To(Succeed())
		Expect(auth.UserLimit()).To(BeZero())
		limit(5)
		Expect(auth.UserLimit()).To(Equal(5))
		auth.SetUserLimitSource(nil)
		Expect(auth.UserLimit()).To(BeZero())
	})

	It("lets exactly one of many concurrent creations take the last place", func() {
		limit(3)
		addUser(auth.ProviderLocal, auth.StatusActive)
		addUser(auth.ProviderLocal, auth.StatusActive)

		var ok, refused atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				err := auth.WithUserSeats(db, func(tx *gorm.DB) error {
					if err := auth.LockUserSeats(tx); err != nil {
						return err
					}
					if err := auth.CheckUserSeat(tx); err != nil {
						return err
					}
					id := uuid.New().String()
					return tx.Create(&auth.User{ID: id, Email: id + "@example.test", Provider: auth.ProviderLocal, Subject: id, Role: auth.RoleUser, Status: auth.StatusActive}).Error
				})
				switch err {
				case nil:
					ok.Add(1)
				case auth.ErrUserLimit:
					refused.Add(1)
				default:
					Fail(err.Error())
				}
			}()
		}
		wg.Wait()
		Expect(ok.Load()).To(Equal(int32(1)))
		Expect(refused.Load()).To(Equal(int32(19)))
		n, err := auth.CountSeatUsers(db)
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(int64(3)))
	})
})
