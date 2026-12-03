// SPDX-License-Identifier: MIT
package catalog

// CheckAddonSource reports whether src can be stored as an add-on library.
func CheckAddonSource(src Source) error {
	if !validSource(src) {
		return ErrInvalid
	}
	return nil
}

// AddIfAbsent stores a library the deployment names. It is trusted startup
// code and takes no actor; it never runs for a request. A record under the same
// ID is never changed: one with another address or signer, or one an
// administrator removed and left a tombstone of, is ErrConflict.
func (s *Sources) AddIfAbsent(src Source) error {
	src.Default, src.Removed, src.Suspended, src.Kind, src.Format = false, false, false, KindAddon, ""
	src.FromFile, src.FileAddons = false, nil
	if !validSource(src) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if have, ok := s.sources[src.ID]; ok {
		if have.Removed || !have.SameLibrary(src) {
			return ErrConflict
		}
		// The deployment naming a library that a file added makes it its own.
		if !have.FromFile {
			return nil
		}
		have.FromFile, have.FileAddons = false, nil
		return s.put(have)
	}
	return s.put(src)
}

// Removed reports whether an administrator removed the shipped library of this
// ID. Only a tombstone is left of it.
func (s *Sources) Removed(sourceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sources[sourceID].Removed
}

// SameLibrary reports whether two records name one add-on library: the same
// address, held to the same signer.
func (s Source) SameLibrary(other Source) bool {
	return (s.Kind == "" || s.Kind == KindAddon) && s.URL == other.URL && s.Policy == other.Policy
}
