package auth

import (
	"errors"
	"sync"
	"sync/atomic"

	"gorm.io/gorm"
)

// ErrUserLimit is returned when creating an account would exceed the
// configured maximum number of users.
var ErrUserLimit = errors.New("user_limit_reached")

// userSeatLockKey is the PostgreSQL advisory lock key held while the number
// of users is checked and a new one is created.
const userSeatLockKey int64 = 0x4c6f63616c414955 // "LocalAIU"

var (
	userLimitSource atomic.Pointer[func() int]
	userSeatMu      sync.Mutex
)

// SetUserLimitSource sets the function that returns the maximum number of
// users (0 means no maximum). A nil function removes the limit.
func SetUserLimitSource(fn func() int) {
	if fn == nil {
		userLimitSource.Store(nil)
		return
	}
	userLimitSource.Store(&fn)
}

// UserLimit returns the current maximum number of users, 0 when there is none.
func UserLimit() int {
	fn := userLimitSource.Load()
	if fn == nil {
		return 0
	}
	if n := (*fn)(); n > 0 {
		return n
	}
	return 0
}

// CountSeatUsers counts the accounts that use a place: every user except the
// internal agent workers.
func CountSeatUsers(tx *gorm.DB) (int64, error) {
	var n int64
	err := tx.Model(&User{}).Where("provider <> ?", ProviderAgentWorker).Count(&n).Error
	return n, err
}

// LockUserSeats serializes account creation. Call it inside WithUserSeats,
// first in the creation transaction, before CheckUserSeat. On PostgreSQL it takes a
// transaction-scoped advisory lock, so the lock also holds across instances;
// it is released at commit or rollback. Its correctness on PostgreSQL assumes
// the READ COMMITTED isolation level, where each statement sees the latest
// commit, so the count after the lock includes the account that held it
// before. On other databases WithUserSeats
// provides the exclusion.
func LockUserSeats(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", userSeatLockKey).Error
}

// WithUserSeats runs fn in a transaction while holding the process-wide
// account creation mutex, which is released after the transaction ends.
// Account creation paths use it with LockUserSeats and CheckUserSeat so that
// two requests cannot both take the last free place.
func WithUserSeats(db *gorm.DB, fn func(tx *gorm.DB) error) error {
	userSeatMu.Lock()
	defer userSeatMu.Unlock()
	return db.Transaction(fn)
}

// CheckUserSeat returns ErrUserLimit when a maximum is set and the number of
// accounts has reached it.
func CheckUserSeat(tx *gorm.DB) error {
	max := UserLimit()
	if max <= 0 {
		return nil
	}
	n, err := CountSeatUsers(tx)
	if err != nil {
		return err
	}
	if n >= int64(max) {
		return ErrUserLimit
	}
	return nil
}
