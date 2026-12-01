// SPDX-License-Identifier: MIT

package routes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// passwordResetTokenTTL is how long a password reset link stays valid.
const passwordResetTokenTTL = time.Hour

// errResetTokenInvalid is returned when a reset token is unknown, expired or
// already redeemed. The three cases share one answer on purpose.
var errResetTokenInvalid = errors.New("invalid or expired reset token")

// forgotPasswordResponse is the answer to every accepted reset request, so the
// caller cannot tell whether the account exists.
var forgotPasswordResponse = map[string]string{"message": "If an active local account exists for that email, a password reset link has been sent."}

// authEmailBaseURL returns the base URL for links sent by email. It reads only
// the configured external base URL. The Host and X-Forwarded-* headers come
// from the client: a link built from them lets an attacker send a victim's
// reset token to a host the attacker controls.
func authEmailBaseURL(appConfig *config.ApplicationConfig) string {
	return strings.TrimRight(strings.TrimSpace(appConfig.ExternalBaseURL), "/")
}

// authEmailEnabled reports whether LocalAI may send password reset and invite
// emails: SMTP must be configured and the external base URL must be set.
func authEmailEnabled(appConfig *config.ApplicationConfig) bool {
	return appConfig.Auth.SMTP.Enabled() && authEmailBaseURL(appConfig) != ""
}

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

type resetPasswordRequest struct {
	Token                   string `json:"token"`
	Password                string `json:"password"`
	AcknowledgeWeakPassword bool   `json:"acknowledge_weak_password"`
}

type smtpTestRequest struct {
	To string `json:"to"`
}

// ForgotPasswordHandler starts a password reset for a local account.
//
// @Summary Request a password reset email
// @Description Sends a single-use password reset link to the email of an active local account. The answer is the same whether or not the account exists, and the email is sent in the background. A new request invalidates the earlier links of the account. Needs SMTP and the external base URL to be configured; otherwise answers 503.
// @Tags auth
// @Accept json
// @Produce json
// @Param request body forgotPasswordRequest true "The account email"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 403 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /api/auth/forgot-password [post]
func ForgotPasswordHandler(db *gorm.DB, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		if appConfig.Auth.DisableLocalAuth {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "local authentication is disabled"})
		}
		if !authEmailEnabled(appConfig) {
			return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "password reset by email is not available on this instance"})
		}

		var body forgotPasswordRequest
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}
		email := strings.ToLower(strings.TrimSpace(body.Email))
		if email == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "email is required"})
		}
		if _, err := mail.ParseAddress(email); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid email address"})
		}

		// The lookup, the token write and the SMTP exchange run after the
		// answer. Their duration depends on whether the account exists, so
		// doing them inline would reveal it through the response time.
		go sendPasswordReset(db, appConfig, email)

		return c.JSON(http.StatusOK, forgotPasswordResponse)
	}
}

// sendPasswordReset issues a new reset token for the active local account with
// this email and mails the link. It does nothing when no such account exists.
func sendPasswordReset(db *gorm.DB, appConfig *config.ApplicationConfig, email string) {
	var user auth.User
	if err := db.Where("LOWER(email) = ? AND provider = ? AND status = ?", email, auth.ProviderLocal, auth.StatusActive).First(&user).Error; err != nil {
		return
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		xlog.Error("failed to generate a password reset token", "user", user.ID, "error", err)
		return
	}
	plaintext := hex.EncodeToString(tokenBytes)

	resetToken := &auth.PasswordResetToken{
		ID:        uuid.New().String(),
		UserID:    user.ID,
		TokenHash: auth.HashAPIKey(plaintext, appConfig.Auth.APIKeyHMACSecret),
		ExpiresAt: time.Now().Add(passwordResetTokenTTL),
	}
	// Only the newest link works: an older email that leaks later is useless.
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", user.ID).Delete(&auth.PasswordResetToken{}).Error; err != nil {
			return err
		}
		return tx.Create(resetToken).Error
	}); err != nil {
		xlog.Error("failed to store a password reset token", "user", user.ID, "error", err)
		return
	}

	resetURL := authEmailBaseURL(appConfig) + "/reset-password?token=" + plaintext
	if err := auth.NewSMTPMailer(appConfig.Auth.SMTP).SendPasswordResetEmail(user.Email, resetURL); err != nil {
		xlog.Error("failed to send a password reset email", "user", user.ID, "error", err)
	}
}

// ResetPasswordHandler redeems a password reset token.
//
// @Summary Set a new password with a reset token
// @Description Redeems the single-use token from a password reset email and sets a new password. All sessions and the other reset tokens of the account are removed.
// @Tags auth
// @Accept json
// @Produce json
// @Param request body resetPasswordRequest true "The token and the new password"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]interface{}
// @Failure 403 {object} map[string]string
// @Router /api/auth/reset-password [post]
func ResetPasswordHandler(db *gorm.DB, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		if appConfig.Auth.DisableLocalAuth {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "local authentication is disabled"})
		}

		var body resetPasswordRequest
		if err := c.Bind(&body); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
		}
		token := strings.TrimSpace(body.Token)
		if token == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "reset token is required"})
		}
		if err := auth.ValidatePasswordStrength(body.Password, auth.PasswordPolicy{AllowWeak: body.AcknowledgeWeakPassword}); err != nil {
			return c.JSON(http.StatusBadRequest, auth.PasswordError(err))
		}
		hash, err := auth.HashPassword(body.Password)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		}

		tokenHash := auth.HashAPIKey(token, appConfig.Auth.APIKeyHMACSecret)
		var userID string
		err = db.Transaction(func(tx *gorm.DB) error {
			var resetToken auth.PasswordResetToken
			if err := tx.Where("token_hash = ?", tokenHash).First(&resetToken).Error; err != nil {
				return errResetTokenInvalid
			}
			if resetToken.UsedAt != nil || !resetToken.ExpiresAt.After(time.Now()) {
				return errResetTokenInvalid
			}
			var user auth.User
			if err := tx.First(&user, "id = ?", resetToken.UserID).Error; err != nil {
				return errResetTokenInvalid
			}
			if user.Provider != auth.ProviderLocal || user.Status != auth.StatusActive {
				return errResetTokenInvalid
			}
			// Deleting the token claims it: of two concurrent redemptions only
			// one removes the row. The other reset links of the account go too.
			res := tx.Where("id = ?", resetToken.ID).Delete(&auth.PasswordResetToken{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errResetTokenInvalid
			}
			if err := tx.Where("user_id = ?", user.ID).Delete(&auth.PasswordResetToken{}).Error; err != nil {
				return err
			}
			if err := tx.Model(&auth.User{}).Where("id = ?", user.ID).Update("password_hash", hash).Error; err != nil {
				return err
			}
			userID = user.ID
			return nil
		})
		if errors.Is(err, errResetTokenInvalid) {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": errResetTokenInvalid.Error()})
		}
		if err != nil {
			xlog.Error("failed to reset a password", "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to update password"})
		}

		if err := auth.DeleteUserSessions(db, userID); err != nil {
			xlog.Warn("failed to remove the sessions after a password reset", "user", userID, "error", err)
		}
		return c.JSON(http.StatusOK, map[string]string{"message": "password has been reset successfully"})
	}
}

// AdminSMTPTestHandler sends a test email. Mount it behind the admin check.
//
// @Summary Send a test email (admin)
// @Description Sends a test email through the configured SMTP server, to the given address or to the email of the calling administrator. Use it to check the SMTP settings.
// @Tags auth
// @Accept json
// @Produce json
// @Param request body smtpTestRequest false "The recipient; defaults to the administrator's email"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 403 {object} map[string]interface{}
// @Failure 502 {object} map[string]string
// @Router /api/auth/admin/smtp/test [post]
func AdminSMTPTestHandler(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		admin := auth.GetUser(c)
		var body smtpTestRequest
		_ = c.Bind(&body)
		to := strings.TrimSpace(body.To)
		if to == "" && admin != nil {
			to = admin.Email
		}
		if to == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "recipient email address is required"})
		}
		mailer := auth.NewSMTPMailer(appConfig.Auth.SMTP)
		if !mailer.Enabled() {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "SMTP is not configured"})
		}
		if err := mailer.SendTestEmail(to); err != nil {
			adminID := ""
			if admin != nil {
				adminID = admin.ID
			}
			xlog.Warn("admin SMTP test failed", "admin", adminID, "error", err)
			return c.JSON(http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("SMTP delivery failed: %v", err)})
		}
		return c.JSON(http.StatusOK, map[string]string{"message": "test email sent to " + to})
	}
}
