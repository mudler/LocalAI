package routes

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/mudler/LocalAI/core/http/auth"
	"gorm.io/gorm"
)

func TestAdminPasswordResetError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"not found", fmt.Errorf("reset: %w", gorm.ErrRecordNotFound), http.StatusNotFound},
		{"not local", auth.ErrPasswordAccountNotLocal, http.StatusBadRequest},
		{"changed", auth.ErrCredentialsChanged, http.StatusConflict},
		{"other", errors.New("db down"), http.StatusInternalServerError},
	} {
		if got, _ := adminPasswordResetError(tc.err); got != tc.status {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.status)
		}
	}
}
