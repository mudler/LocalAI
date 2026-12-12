// Package relaytoken signs and verifies short-lived enrolment tokens for the
// P2P relay. A token is a set of Claims signed with an Ed25519 key. The relay
// holds only public keys, so it can check a token but never mint one.
//
// Wire form: base64url(payload) "." base64url(signature), both without
// padding. The payload is JSON. The signature covers a fixed domain prefix
// followed by the payload bytes exactly as transmitted, so the verifier never
// re-encodes the claims and no two distinct claim sets share a signing input.
package relaytoken

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Errors returned by Verify. They never carry any part of the token, so a
// caller can log them without leaking it.
var (
	ErrMalformed    = errors.New("relaytoken: malformed token")
	ErrUnknownKey   = errors.New("relaytoken: unknown key id")
	ErrBadSignature = errors.New("relaytoken: bad signature")
	ErrExpired      = errors.New("relaytoken: token expired")
	ErrNotYetValid  = errors.New("relaytoken: token not yet valid")
)

// wireVersion is bumped when the payload layout changes in a way an old
// verifier must not accept.
const wireVersion = 1

// signingDomain separates these signatures from any other use of the same key.
const signingDomain = "localai-relay-enrolment-v1\n"

// Claims is what a token asserts. It carries no secret.
type Claims struct {
	Issuer      string
	KeyID       string
	Tenant      string
	Peer        string
	IssuedAt    time.Time
	Expires     time.Time
	MaxMembers  int
	MaxPasses   int
	MaxCircuits int
	RateBPS     int64
}

// payload is the signed JSON form. Times are whole seconds since the epoch.
type payload struct {
	V           int    `json:"v"`
	Issuer      string `json:"iss"`
	KeyID       string `json:"kid"`
	Tenant      string `json:"ten"`
	Peer        string `json:"peer"`
	IssuedAt    int64  `json:"iat"`
	Expires     int64  `json:"exp"`
	MaxMembers  int    `json:"mm"`
	MaxPasses   int    `json:"mp"`
	MaxCircuits int    `json:"mc"`
	RateBPS     int64  `json:"rate"`
}

var b64 = base64.RawURLEncoding

func signingInput(body []byte) []byte {
	return append([]byte(signingDomain), body...)
}

// Sign returns a token for c signed with priv.
func Sign(priv ed25519.PrivateKey, c Claims) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("relaytoken: invalid private key length")
	}
	if c.KeyID == "" {
		// The relay picks the key by this id and records it with the
		// enrolment, so that removing the key ends the enrolment.
		return "", errors.New("relaytoken: key id is required")
	}
	if c.Tenant == "" {
		return "", errors.New("relaytoken: tenant is required")
	}
	if c.Peer == "" {
		return "", errors.New("relaytoken: peer is required")
	}
	if !c.Expires.After(c.IssuedAt) {
		return "", errors.New("relaytoken: expiry must be after the issue time")
	}
	body, err := json.Marshal(payload{
		V: wireVersion, Issuer: c.Issuer, KeyID: c.KeyID, Tenant: c.Tenant, Peer: c.Peer,
		IssuedAt: c.IssuedAt.Unix(), Expires: c.Expires.Unix(),
		MaxMembers: c.MaxMembers, MaxPasses: c.MaxPasses, MaxCircuits: c.MaxCircuits,
		RateBPS: c.RateBPS,
	})
	if err != nil {
		return "", fmt.Errorf("relaytoken: encode claims: %w", err)
	}
	sig := ed25519.Sign(priv, signingInput(body))
	return b64.EncodeToString(body) + "." + b64.EncodeToString(sig), nil
}

// KeySet maps a key id to the public key that verifies tokens naming it.
// Removing an id retires every token signed under it.
type KeySet map[string]ed25519.PublicKey

// LoadKeySet reads a file of "kid base64-public-key" lines. Blank lines and
// lines starting with # are ignored. Duplicate ids and keys of the wrong
// length are errors, so a typo cannot silently drop or shadow a key.
func LoadKeySet(path string) (KeySet, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("relaytoken: read key set: %w", err)
	}
	ks := KeySet{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, fmt.Errorf("relaytoken: key set line %d: want \"kid key\"", n)
		}
		raw, err := base64.StdEncoding.DecodeString(f[1])
		if err != nil {
			return nil, fmt.Errorf("relaytoken: key set line %d: bad base64", n)
		}
		if len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("relaytoken: key set line %d: key must be %d bytes", n, ed25519.PublicKeySize)
		}
		if _, dup := ks[f[0]]; dup {
			return nil, fmt.Errorf("relaytoken: key set line %d: duplicate key id", n)
		}
		ks[f[0]] = ed25519.PublicKey(raw)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("relaytoken: read key set: %w", err)
	}
	return ks, nil
}

// Verify checks the signature and the time window of token and returns its
// claims. A token is valid from IssuedAt-skew up to, but not including,
// Expires. Skew only widens the not-before side: the expiry is exact.
func (k KeySet) Verify(token string, now time.Time, skew time.Duration) (Claims, error) {
	encBody, encSig, ok := strings.Cut(token, ".")
	if !ok || strings.Contains(encSig, ".") {
		return Claims{}, ErrMalformed
	}
	body, err := b64.DecodeString(encBody)
	if err != nil {
		return Claims{}, ErrMalformed
	}
	sig, err := b64.DecodeString(encSig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Claims{}, ErrMalformed
	}
	var p payload
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || dec.More() || p.V != wireVersion {
		return Claims{}, ErrMalformed
	}
	// The key id is read before the signature is checked, only to pick the
	// key. Nothing else in the payload is trusted until the check passes.
	pub, found := k[p.KeyID]
	if !found || len(pub) != ed25519.PublicKeySize {
		return Claims{}, ErrUnknownKey
	}
	if !ed25519.Verify(pub, signingInput(body), sig) {
		return Claims{}, ErrBadSignature
	}
	c := Claims{
		Issuer: p.Issuer, KeyID: p.KeyID, Tenant: p.Tenant, Peer: p.Peer,
		IssuedAt: time.Unix(p.IssuedAt, 0).UTC(), Expires: time.Unix(p.Expires, 0).UTC(),
		MaxMembers: p.MaxMembers, MaxPasses: p.MaxPasses, MaxCircuits: p.MaxCircuits,
		RateBPS: p.RateBPS,
	}
	if c.Tenant == "" || c.Peer == "" || !c.Expires.After(c.IssuedAt) {
		return Claims{}, ErrMalformed
	}
	if !now.Before(c.Expires) {
		return Claims{}, ErrExpired
	}
	if c.IssuedAt.After(now.Add(skew)) {
		return Claims{}, ErrNotYetValid
	}
	return c, nil
}
