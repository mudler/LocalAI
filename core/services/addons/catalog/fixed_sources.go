// SPDX-License-Identifier: MIT
package catalog

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"strings"
	"unicode"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/mudler/LocalAI/internal/strictjson"
)

// fixedSource has only publisher-declarable fields. An install request is not
// permission to apply these definitions. Never decode into a store Source:
// store flags, credentials, mirrors and verification switches are host-owned.
type fixedSource struct {
	ID, Name, URL, Format string
	Kind                  Kind
	Policy                VerificationPolicy
	ImagePolicy           *VerificationPolicy
}

// parseFixedSources parses the value of /librarySources in the signed image's
// manifest.json. Absence is handled by the caller; an explicit empty list or
// null is not a request. Validate the entire set before returning any entry.
func parseFixedSources(raw json.RawMessage) ([]fixedSource, error) {
	var entries []json.RawMessage
	if len(raw) > 32*1024 || json.Unmarshal(raw, &entries) != nil || len(entries) == 0 || len(entries) > 8 {
		return nil, fmt.Errorf("librarySources requires 1 to 8 declarations of at most 32 KiB in total")
	}
	ids, addresses := map[string]bool{}, map[string]bool{}
	var out []fixedSource
	for i, entry := range entries {
		src, err := parseFixedSource(entry)
		if err != nil {
			return nil, fmt.Errorf("librarySources[%d]: %w", i, err)
		}
		address := libraryAddress(src.URL)
		if ids[src.ID] || addresses[address] {
			return nil, fmt.Errorf("librarySources[%d]: repeated ID or address", i)
		}
		ids[src.ID], addresses[address] = true, true
		out = append(out, src)
	}
	return out, nil
}

func parseFixedSource(raw json.RawMessage) (src fixedSource, err error) {
	fields, err := strictjson.Object(raw, "id", "name", "url", "kind", "format", "policy", "imagePolicy")
	if err != nil {
		return src, err
	}
	for key, into := range map[string]any{"id": &src.ID, "name": &src.Name, "url": &src.URL, "format": &src.Format, "kind": &src.Kind} {
		if err := json.Unmarshal(fields[key], into); err != nil {
			return src, fmt.Errorf("missing or invalid %s", key)
		}
	}
	if !ValidSourceID(src.ID) || src.ID == "local-file" || src.ID == OfficialLibraryID || src.ID == OfficialBackendLibraryID || src.ID == OfficialModelLibraryID {
		return src, fmt.Errorf("invalid or reserved source ID")
	}
	if strings.TrimSpace(src.Name) == "" || len(src.Name) > 256 || strings.IndexFunc(src.Name, unicode.IsControl) >= 0 {
		return src, fmt.Errorf("invalid source name")
	}
	if !(src.Kind == KindAddon && src.Format == "library" || (src.Kind == KindModel || src.Kind == KindBackend) && src.Format == FormatGallery) {
		return src, fmt.Errorf("unsupported kind and format")
	}
	ref, ok := strings.CutPrefix(src.URL, "oci://")
	if !ok || len(src.URL) > 2048 {
		return src, fmt.Errorf("source requires a fixed OCI reference")
	}
	u, err := url.Parse(src.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return src, fmt.Errorf("invalid OCI source address")
	}
	if _, err := name.ParseReference(ref, name.StrictValidation); err != nil {
		return src, fmt.Errorf("source requires an explicit OCI repository and tag or digest")
	}
	src.Policy, err = parseFixedPolicy(fields["policy"])
	if err != nil {
		return src, err
	}
	if raw, ok := fields["imagePolicy"]; ok {
		if src.Kind != KindBackend {
			return src, fmt.Errorf("imagePolicy is for backend galleries only")
		}
		p, err := parseFixedPolicy(raw)
		if err != nil {
			return src, err
		}
		src.ImagePolicy = &p
	}
	return src, nil
}

func parseFixedPolicy(raw json.RawMessage) (VerificationPolicy, error) {
	var p VerificationPolicy
	if _, err := strictjson.Object(raw, "issuer", "identity", "identityRegex", "sourceRepository"); err != nil {
		return p, err
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	p.RequireSignature = true
	if err := p.Check(); err != nil {
		return p, err
	}
	if !p.ValidForAddon() {
		return p, fmt.Errorf("identityRegex requires a sourceRepository")
	}
	return p, nil
}

// CheckFixedSources preflights a verified manifest request without modifying the store.
func (s *Sources) CheckFixedSources(raw json.RawMessage) error { return s.fixedSources(raw, false) }

// ApplyFixedSources repeats preflight under the store lock. Caller must have
// obtained operator approval; there is deliberately no source-management verb.
func (s *Sources) ApplyFixedSources(raw json.RawMessage) error { return s.fixedSources(raw, true) }
func (s *Sources) fixedSources(raw json.RawMessage, apply bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fixedSourcesLocked(raw, apply)
}

func (s *Sources) fixedSourcesLocked(raw json.RawMessage, apply bool) error {
	entries, err := parseFixedSources(raw)
	if err != nil {
		return err
	}
	next := maps.Clone(s.sources)
	changed := false
	for _, e := range entries {
		src := Source{ID: e.ID, Name: e.Name, URL: e.URL, Kind: e.Kind, Enabled: true, Policy: e.Policy, ImagePolicy: e.ImagePolicy, Fixed: true}
		if e.Format == FormatGallery {
			src.Format = FormatGallery
		}
		if have, ok := next[src.ID]; ok {
			// A previously unrestricted add-on source with exactly the same definition is already sufficient.
			if have.Kind == "" {
				have.Kind = KindAddon
			}
			if have.Kind == KindAddon {
				have.Fixed = true
			}
			if !reflect.DeepEqual(have, src) {
				return fmt.Errorf("%w: source %q differs or is disabled or removed", ErrConflict, e.ID)
			}
			continue
		}
		if s.addressInUse(src.URL) {
			return fmt.Errorf("%w: %q", ErrAddressInUse, e.ID)
		}
		next[e.ID] = src
		changed = true
	}
	if apply && changed {
		if err := s.persist(next); err != nil {
			return err
		}
		s.sources = next
		s.fresh = false
	}
	return nil
}

// CheckFixedBundle ensures the unsigned transport descriptor cannot cause a
// second library to be added alongside the reviewed signed declarations.
func (s *Sources) CheckFixedBundle(raw json.RawMessage, lib Source) error {
	es, err := parseFixedSources(raw)
	if err != nil {
		return err
	}
	for _, e := range es {
		if e.Kind == KindAddon && e.ID == lib.ID && e.URL == lib.URL && e.Policy == lib.Policy {
			return s.CheckFixedSources(raw)
		}
	}
	return fmt.Errorf("%w: package library must match a signed add-on source", ErrConflict)
}
