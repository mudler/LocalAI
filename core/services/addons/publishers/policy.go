// SPDX-License-Identifier: MIT
// Package publishers stores the owning host's repository-scoped publisher policy.
package publishers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/distribution/reference"
	"github.com/sigstore/sigstore-go/pkg/root"
)

var (
	ErrInvalid     = errors.New("invalid publisher")
	ErrFingerprint = errors.New("fingerprint does not match")
	ErrChanged     = errors.New("publisher policy changed; review again")
	ErrUnavailable = errors.New("publisher policy unavailable")
)

const MaxRootBytes = 256 << 10

type Draft struct {
	Label        string   `json:"label"`
	TrustedRoot  []byte   `json:"trustedRoot" swaggertype:"string" format:"base64"`
	Issuer       string   `json:"issuer"`
	Identity     string   `json:"identity"`
	Repositories []string `json:"repositories"`
}
type Publisher struct {
	ID           string   `json:"id,omitempty"`
	Label        string   `json:"label"`
	Fingerprint  string   `json:"fingerprint"`
	Issuer       string   `json:"issuer"`
	Identity     string   `json:"identity"`
	Repositories []string `json:"repositories"`
	Revision     uint64   `json:"revision,omitempty"`
}
type Profile struct {
	Publisher
	TrustedRoot []byte `json:"trustedRoot"`
}
type Snapshot struct {
	Revision uint64
	Profiles []Profile
}
type Review struct {
	Revision    uint64    `json:"revision"`
	Publisher   Publisher `json:"publisher"`
	ReviewToken string    `json:"reviewToken,omitempty"`
}
type Enrollment struct {
	Draft
	ExpectedFingerprint string `json:"expectedFingerprint"`
	ReviewToken         string `json:"reviewToken"`
}

// CanonicalRepository accepts an explicit, canonical registry and repository only.
func CanonicalRepository(s string) (string, error) {
	n, err := reference.ParseNamed(s)
	if err != nil || len(s) > 255 || strings.ToLower(s) != s || !reference.IsNameOnly(n) || n.Name() != s {
		return "", ErrInvalid
	}
	return n.Name(), nil
}
func plain(s string, max int) bool {
	return s != "" && len(s) <= max && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}
func exactIssuer(s string) bool {
	u, e := url.Parse(s)
	return e == nil && plain(s, 2048) && !strings.ContainsAny(s, "*?") && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.RawQuery == ""
}
func validate(d Draft) (Publisher, error) {
	if !plain(d.Label, 128) || !exactIssuer(d.Issuer) || !plain(d.Identity, 2048) || strings.ContainsAny(d.Identity, "*?") {
		return Publisher{}, ErrInvalid
	}
	if len(d.Repositories) == 0 || len(d.Repositories) > 64 {
		return Publisher{}, ErrInvalid
	}
	if len(d.TrustedRoot) == 0 || len(d.TrustedRoot) > MaxRootBytes || bytes.Contains(bytes.ToUpper(d.TrustedRoot), []byte("PRIVATE KEY")) {
		return Publisher{}, ErrInvalid
	}
	repos := slices.Clone(d.Repositories)
	slices.Sort(repos)
	for i, r := range repos {
		if _, err := CanonicalRepository(r); err != nil || i > 0 && repos[i-1] == r {
			return Publisher{}, ErrInvalid
		}
	}
	tr, err := root.NewTrustedRootFromJSON(d.TrustedRoot)
	if err != nil || len(tr.FulcioCertificateAuthorities()) == 0 || len(tr.RekorLogs()) == 0 || len(tr.CTLogs()) == 0 {
		return Publisher{}, ErrInvalid
	}
	digest := sha256.Sum256(d.TrustedRoot)
	return Publisher{Label: d.Label, Fingerprint: hex.EncodeToString(digest[:]), Issuer: d.Issuer, Identity: d.Identity, Repositories: repos}, nil
}
