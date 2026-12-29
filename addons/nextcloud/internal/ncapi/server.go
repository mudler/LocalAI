// SPDX-License-Identifier: MIT

// Package ncapi is the part of the Nextcloud HTTP API that the Nextcloud
// add-on uses. In this version that is Login Flow v2, the flow Nextcloud's own
// desktop and mobile clients use to obtain an app password: the person
// approves the add-on in the browser, with their normal login and their second
// factor, and Nextcloud hands the add-on a revocable app password. The add-on
// never sees or asks for the account password.
//
// The package talks to one server: the one the person typed. Redirects are
// refused, so a server cannot send a request to another host, and a server
// with a self-signed certificate is reached only when the address pins the
// SHA-256 fingerprint of that certificate. Every address the server hands
// back (the login page, the poll endpoint) is checked to be on the same host
// as the typed address before it is used or shown.
package ncapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
)

// PinPrefix starts the fingerprint in the address of a server.
const PinPrefix = "sha256="

// MaxServerBytes bounds the address of a server.
const MaxServerBytes = 400

// Server is the one server of a connection: its address and, for a
// self-signed certificate, the fingerprint to accept.
type Server struct {
	// Base is scheme://host[:port][/prefix] with no trailing slash, no user
	// information, no query and no fragment.
	Base *url.URL
	// Pin is the lower-case hex SHA-256 of the certificate to accept, or "".
	Pin string
}

// ParseServer reads the address a person typed: http or https, a host, an
// optional port and path prefix (Nextcloud may live in a sub-directory), and
// optionally #sha256=<64 hex digits> (https only). Anything else is refused.
func ParseServer(key string) (Server, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > MaxServerBytes {
		return Server{}, errors.New("the server address is empty or too long")
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f || r == '\\' || r == ' ' {
			return Server{}, errors.New("the server address has a character that is not allowed")
		}
	}
	u, err := url.Parse(key)
	if err != nil {
		return Server{}, errors.New("the server address is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Server{}, errors.New("the server address must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Opaque != "" {
		return Server{}, errors.New("the server address is a host with an optional port and path, with no user name, password or query")
	}
	var pin string
	if u.Fragment != "" || strings.Contains(key, "#") {
		f := u.Fragment
		if !strings.HasPrefix(strings.ToLower(f), PinPrefix) {
			return Server{}, errors.New("after # the server address may only hold sha256=<fingerprint>")
		}
		if u.Scheme != "https" {
			return Server{}, errors.New("a certificate fingerprint goes with an https address")
		}
		pin = strings.ReplaceAll(strings.ToLower(f[len(PinPrefix):]), ":", "")
		if b, err := hex.DecodeString(pin); err != nil || len(b) != sha256.Size {
			return Server{}, errors.New("the fingerprint is 64 hexadecimal digits (SHA-256)")
		}
	}
	if p := u.EscapedPath(); strings.Contains(p, "..") || strings.Contains(p, "//") || strings.Contains(p, "%") {
		return Server{}, errors.New("the server address path is not valid")
	}
	b := *u
	b.Fragment, b.RawFragment = "", ""
	b.Path = strings.TrimRight(b.Path, "/")
	b.RawPath = ""
	return Server{Base: &b, Pin: pin}, nil
}

// Key is the address as it is stored in a connection: the base address, with
// the pin when there is one.
func (s Server) Key() string {
	if s.Base == nil {
		return ""
	}
	if s.Pin != "" {
		return s.Base.String() + "#" + PinPrefix + s.Pin
	}
	return s.Base.String()
}

// Label is the address without a fingerprint, for a line the person reads.
func (s Server) Label() string {
	if s.Base == nil {
		return ""
	}
	return s.Base.String()
}

// Plain reports whether the address is plain http, which sends the app
// password in clear text.
func (s Server) Plain() bool { return s.Base != nil && s.Base.Scheme == "http" }

// sameOrigin reports whether u is on the scheme and host of the server.
func (s Server) sameOrigin(u *url.URL) bool {
	return s.Base != nil && u != nil && strings.EqualFold(u.Scheme, s.Base.Scheme) && strings.EqualFold(u.Host, s.Base.Host)
}

// Within parses raw and returns it only when it is an http(s) address on the
// host of the server, under the path prefix of the server, with no user
// information. Nextcloud builds these from its own configured address, so a
// proxy that rewrites the host makes them differ; that is refused rather than
// followed, because an address in an answer is the server's word, not the
// person's.
func (s Server) Within(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Fragment != "" || !s.sameOrigin(u) {
		return nil, ErrForeignAddress
	}
	prefix := s.Base.Path
	if prefix != "" && u.Path != prefix && !strings.HasPrefix(u.Path, prefix+"/") {
		return nil, ErrForeignAddress
	}
	if strings.Contains(u.EscapedPath(), "..") {
		return nil, ErrForeignAddress
	}
	return u, nil
}

// ErrForeignAddress means the server answered with an address that is not on
// the server the person typed.
var ErrForeignAddress = errors.New("the server answered with an address on another host, which the add-on does not use")
