// SPDX-License-Identifier: MIT
package catalog

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

// A library that a signed file adds is not one the administrator chose: the
// file states its address and names, and no signature covers them. So it serves
// only the add-ons installed from its files (see Source.serves) and may not
// take the address of a library the host knows.

// ErrAddressInUse is a library from a file that names the address of a library
// the host has or removed.
var ErrAddressInUse = fmt.Errorf("%w: another library has this address", ErrConflict)

// AddFromFile stores the library of an installed signed file, or records that
// addonID was installed from it. A library under the same ID that differs, or
// was removed, is ErrConflict; a new ID with a known address is
// ErrAddressInUse. A library that no file added is left as it is.
func (s *Sources) AddFromFile(src Source, addonID string) error {
	src.Default, src.Removed, src.Suspended, src.Kind, src.Format, src.Mirrors = false, false, false, KindAddon, "", nil
	if !validSource(src) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if have, ok := s.sources[src.ID]; ok {
		if have.Removed || !have.SameLibrary(src) {
			return ErrConflict
		}
		return s.serve(have, addonID)
	}
	if s.addressInUse(src.URL) {
		return ErrAddressInUse
	}
	src.FromFile, src.FileAddons = true, []string{addonID}
	return s.put(src)
}

// ServeFileAddon records that addonID was installed from a file of a library
// the host already has. It changes only a library that a file added.
func (s *Sources) ServeFileAddon(sourceID, addonID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	have, ok := s.sources[sourceID]
	if !ok || have.Removed {
		return fmt.Errorf("%w: %q", ErrNotFound, sourceID)
	}
	return s.serve(have, addonID)
}

// serve is ServeFileAddon under s.mu.
func (s *Sources) serve(have Source, addonID string) error {
	if !have.FromFile || slices.Contains(have.FileAddons, addonID) {
		return nil
	}
	have.FileAddons = append(slices.Clone(have.FileAddons), addonID)
	return s.put(have)
}

// serves reports whether src may offer this entry at all. It does not depend
// on the other libraries, so one that is off or failing hands nothing over.
func (s Source) serves(kind Kind, id string) bool {
	return !s.FromFile || (kind == KindAddon && slices.Contains(s.FileAddons, id))
}

// put persists one record. The caller holds s.mu.
func (s *Sources) put(src Source) error {
	next := map[string]Source{}
	for id, v := range s.sources {
		next[id] = v
	}
	next[src.ID] = src
	if err := s.persist(next); err != nil {
		return err
	}
	s.sources = next
	return nil
}

// URLInUse reports whether a library of any kind, removed ones that left a
// record included, has this address or mirrors it.
func (s *Sources) URLInUse(address string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addressInUse(address)
}

func (s *Sources) addressInUse(address string) bool {
	want := libraryAddress(address)
	for _, v := range s.sources {
		for _, have := range append([]string{v.URL}, v.Mirrors...) {
			if libraryAddress(have) == want {
				return true
			}
		}
	}
	return false
}

// libraryAddress is the form addresses are compared in, so that another
// spelling of one library is not taken for a second one.
func libraryAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	scheme := strings.ToLower(u.Scheme)
	host, port := strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), u.Port()
	if (port == "443" && (scheme == "https" || scheme == "oci")) || (port == "80" && scheme == "http") {
		port = ""
	}
	if scheme == "oci" && (host == "docker.io" || host == "registry-1.docker.io") {
		host = name.DefaultRegistry
	}
	switch {
	case port != "":
		host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		host = "[" + host + "]"
	}
	if scheme == "oci" {
		// The parsed name carries the implied tag and repository prefix.
		if ref, err := name.ParseReference(host + u.Path); err == nil {
			return "oci://" + ref.Name()
		}
	}
	out := scheme + "://" + host + path.Clean("/"+u.Path)
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}
