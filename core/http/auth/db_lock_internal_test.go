package auth

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsLockTimeout(t *testing.T) {
	lock := fmt.Errorf("failed to migrate auth tables: %w", &pgconn.PgError{Code: "55P03"})
	if !isLockTimeout(lock) {
		t.Fatal("a wrapped 55P03 error must be a lock timeout")
	}
	if isLockTimeout(&pgconn.PgError{Code: "42P07"}) {
		t.Fatal("another SQLSTATE must not be a lock timeout")
	}
	if isLockTimeout(errors.New("boom")) {
		t.Fatal("a plain error must not be a lock timeout")
	}
}
