// SPDX-License-Identifier: MIT

package authcmd

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/http/auth"
	"golang.org/x/term"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Command struct {
	ResetPassword ResetPasswordCommand `cmd:"" help:"Reset an existing local account password and revoke its sessions and reset tokens"`
}

type ResetPasswordCommand struct {
	Email           string `required:"" help:"Email of the existing local account"`
	PasswordStdin   bool   `help:"Read the new password from standard input instead of prompting"`
	DataPath        string `env:"LOCALAI_DATA_PATH" type:"path" default:"${basepath}/data" help:"Server data directory containing database.db"`
	AuthDatabaseURL string `env:"LOCALAI_AUTH_DATABASE_URL,DATABASE_URL" help:"Server auth database (postgres:// URL or SQLite file); overrides --data-path"`
}

func (c *ResetPasswordCommand) Run() error {
	return c.run(os.Stdin, os.Stdout, func(prompt string) ([]byte, error) {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return nil, errors.New("interactive password entry requires a terminal; use --password-stdin for automation")
		}
		fmt.Fprint(os.Stderr, prompt)
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return password, err
	})
}

func (c *ResetPasswordCommand) run(input io.Reader, output io.Writer, prompt func(string) ([]byte, error)) error {
	password, err := readPassword(input, c.PasswordStdin, prompt)
	if err != nil {
		return err
	}
	if err := auth.ValidatePasswordStrength(password); err != nil {
		return err
	}
	databaseURL := c.AuthDatabaseURL
	if databaseURL == "" {
		if c.DataPath == "" || c.DataPath == "-" {
			return errors.New("set --auth-database-url or a persistent --data-path")
		}
		databaseURL = filepath.Join(c.DataPath, "database.db")
	}
	db, err := openDatabase(databaseURL)
	if err != nil {
		// Driver errors can include credentials from a PostgreSQL DSN.
		return errors.New("cannot open auth database; check the configured database and access permissions")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()
	if err := resetPassword(db, c.Email, password); err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, "Password reset successfully. All sessions and password-reset tokens for the account were revoked.")
	return err
}

func readPassword(input io.Reader, stdin bool, prompt func(string) ([]byte, error)) (string, error) {
	if stdin {
		// Permit a trailing LF or CRLF, but preserve spaces in the password.
		b, err := io.ReadAll(io.LimitReader(input, auth.MaxPasswordLength+3))
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}
		password := string(b)
		if strings.HasSuffix(password, "\n") {
			password = strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r")
		}
		if strings.ContainsAny(password, "\r\n") {
			return "", errors.New("standard input must contain a single password")
		}
		return password, nil
	}
	first, err := prompt("New password: ")
	if err != nil {
		return "", err
	}
	second, err := prompt("Confirm new password: ")
	if err != nil {
		return "", err
	}
	if string(first) != string(second) {
		return "", errors.New("passwords do not match")
	}
	return string(first), nil
}

func openDatabase(databaseURL string) (*gorm.DB, error) {
	if strings.HasPrefix(databaseURL, "postgres://") || strings.HasPrefix(databaseURL, "postgresql://") {
		return gorm.Open(postgres.Open(databaseURL), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	}
	base, query, _ := strings.Cut(databaseURL, "?")
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	// Recovery must never create a fresh database or migrate the server schema.
	values.Set("mode", "rw")
	if !strings.HasPrefix(base, "file:") {
		base = "file:" + base
	}
	return auth.OpenSQLiteFile(base + "?" + values.Encode())
}

func resetPassword(db *gorm.DB, email, password string) error {
	if err := auth.ValidatePasswordStrength(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var users []auth.User
		if err := tx.Where("LOWER(email) = ?", strings.ToLower(strings.TrimSpace(email))).Limit(2).Find(&users).Error; err != nil {
			return fmt.Errorf("find account: %w", err)
		}
		if len(users) == 0 {
			return errors.New("account not found")
		}
		if len(users) != 1 {
			return errors.New("email matches multiple accounts; resolve the ambiguity before resetting a password")
		}
		user := users[0]
		if user.Provider != auth.ProviderLocal {
			return errors.New("password reset is only available for local accounts; use the identity provider for GitHub/OIDC accounts")
		}
		_, err := auth.ReplacePasswordInTransaction(tx, user.ID, hash, nil)
		return err
	})
}
