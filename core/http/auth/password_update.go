package auth

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrPasswordAccountNotLocal = errors.New("password change is only available for local accounts")

// ReplacePasswordInTransaction updates a password and revokes every session
// and reset token while holding the user row. expectedVersion is nil for an
// administrative reset and set for a change based on an earlier credential
// check. A beforeChange callback runs after that lock is held, which lets an
// email reset claim its token without reversing the user-then-token lock order.
// The caller must supply a transaction.
func ReplacePasswordInTransaction(tx *gorm.DB, userID, hash string, expectedVersion *uint64, beforeChange ...func(*gorm.DB) error) (uint64, error) {
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "id = ?", userID).Error; err != nil {
		return 0, err
	}
	if user.Provider != ProviderLocal {
		return 0, ErrPasswordAccountNotLocal
	}
	if expectedVersion != nil && user.CredentialVersion != *expectedVersion {
		return 0, ErrCredentialsChanged
	}
	for _, claim := range beforeChange {
		if err := claim(tx); err != nil {
			return 0, err
		}
	}

	newVersion := user.CredentialVersion + 1
	result := tx.Model(&User{}).
		Where("id = ? AND credential_version = ?", user.ID, user.CredentialVersion).
		Updates(map[string]any{"password_hash": hash, "credential_version": newVersion})
	if result.Error != nil {
		return 0, fmt.Errorf("update password: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return 0, ErrCredentialsChanged
	}
	if err := tx.Where("user_id = ?", user.ID).Delete(&Session{}).Error; err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	if err := tx.Where("user_id = ?", user.ID).Delete(&PasswordResetToken{}).Error; err != nil {
		return 0, fmt.Errorf("revoke reset tokens: %w", err)
	}
	return newVersion, nil
}

// ReplacePassword performs an administrative password reset.
func ReplacePassword(db *gorm.DB, userID, hash string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		_, err := ReplacePasswordInTransaction(tx, userID, hash, nil)
		return err
	})
}

// ChangePassword replaces a password only if the credential version observed
// when the old password was checked is still current, then creates the sole
// replacement session in the same transaction.
func ChangePassword(db *gorm.DB, userID, hash string, expectedVersion uint64, hmacSecret string) (string, error) {
	var token string
	err := db.Transaction(func(tx *gorm.DB) error {
		newVersion, err := ReplacePasswordInTransaction(tx, userID, hash, &expectedVersion)
		if err != nil {
			return err
		}
		token, err = createSession(tx, userID, nil, newVersion, hmacSecret)
		return err
	})
	return token, err
}
