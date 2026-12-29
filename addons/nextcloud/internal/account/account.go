// SPDX-License-Identifier: MIT

// Package account is the connection a person gave the Nextcloud add-on: the
// server, the login name and the app password that Nextcloud issued through
// Login Flow v2. The host keeps the whole record sealed (AES-256-GCM, tied to
// the binding) as the credential of the connection and hands it over with each
// call, so the add-on stores none of it. The record is JSON with a version and
// a field the add-on does not know is refused.
//
// The record holds an app password and nothing else that could log in. The
// account password of the person is never asked for, never part of the record
// and never stored.
package account

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/nextcloud/internal/ncapi"
)

// Version is the one version of the record.
const Version = 1

// Limits of the record.
const (
	// MaxBytes is the largest record this add-on seals. It is below the
	// largest credential the host passes (contract.MaxCredentialBytes).
	MaxBytes       = 4096
	MaxUsername    = 256
	MaxAppPassword = 512
)

// Account is one Nextcloud login.
type Account struct {
	Version int `json:"version"`
	// Server is the address with its optional #sha256= pin, as the person
	// typed it (ncapi.Server.Key).
	Server   string `json:"server"`
	Username string `json:"username"`
	// AppPassword is the app password of Login Flow v2.
	AppPassword string `json:"appPassword"`
}

// Errors of Parse. Their text never holds the record.
var (
	ErrMalformed = errors.New("the saved connection is not readable; connect to Nextcloud again")
	ErrInvalid   = errors.New("the saved connection is not valid")
)

// Parse reads and checks the credential of a call.
func Parse(token string) (Account, error) {
	if token == "" || len(token) > MaxBytes {
		return Account{}, ErrMalformed
	}
	var a Account
	dec := json.NewDecoder(bytes.NewReader([]byte(token)))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil {
		return Account{}, ErrMalformed
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Account{}, ErrMalformed
	}
	if err := a.Validate(); err != nil {
		return Account{}, err
	}
	return a, nil
}

// Encode is the record as the page seals it. It validates first.
func (a Account) Encode() (string, error) {
	if a.Version == 0 {
		a.Version = Version
	}
	if err := a.Validate(); err != nil {
		return "", err
	}
	// #nosec G117 -- the record is the credential: the host seals this string and never logs it
	b, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	if len(b) > MaxBytes {
		return "", fmt.Errorf("%w: it is longer than %d bytes", ErrInvalid, MaxBytes)
	}
	return string(b), nil
}

func invalid(what string) error { return fmt.Errorf("%w: %s", ErrInvalid, what) }

// Validate checks every field. The messages name the field and never its value.
func (a Account) Validate() error {
	if a.Version != Version {
		return ErrMalformed
	}
	srv, err := ncapi.ParseServer(a.Server)
	if err != nil || srv.Key() != a.Server {
		// The record keeps the canonical address, so a copy of it is the key
		// the host compares with the list of the connection.
		return invalid("server")
	}
	if a.Username == "" || len(a.Username) > MaxUsername || hasControl(a.Username) {
		return invalid("username")
	}
	if a.AppPassword == "" || len(a.AppPassword) > MaxAppPassword || hasControl(a.AppPassword) {
		return invalid("appPassword")
	}
	return nil
}

// ServerAddr is the parsed address of the record.
func (a Account) ServerAddr() (ncapi.Server, error) { return ncapi.ParseServer(a.Server) }

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || r == ' ' {
			return true
		}
	}
	return !utf8.ValidString(s)
}
