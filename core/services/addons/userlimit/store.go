// SPDX-License-Identifier: MIT

// Package userlimit keeps the most user accounts that add-ons ask this server
// to allow. Each add-on holds one value; the lowest positive value wins.
package userlimit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/xlog"
)

const (
	// MinLimit and MaxLimit bound a value an add-on may set.
	MinLimit = 1
	MaxLimit = 1_000_000

	// maxFile bounds what is read: one short entry per add-on.
	maxFile = 64 << 10
)

var (
	// ErrForbidden is a call by a package that may not set the limit.
	ErrForbidden = errors.New("this add-on may not set the user limit")
	// ErrRange is a value outside MinLimit..MaxLimit.
	ErrRange = fmt.Errorf("max must be a whole number from %d to %d", MinLimit, MaxLimit)
)

type entry struct {
	// Key is the grant key of the package that set the value.
	Key string `json:"key"`
	Max int    `json:"max"`
}

type document struct {
	Version int              `json:"version"`
	Limits  map[string]entry `json:"limits"`
}

// Manager owns the limits of one process. A stored limit applies from Open on,
// before the add-on journal is known; the first Sync removes the stale ones.
// So it fails closed: a limit is never lifted for lack of information.
type Manager struct {
	path string
	// holds answers the key of the package of an add-on that may set the
	// limit now, or "". It is asked at every Set.
	holds func(addonID string) string
	// revoked reports that a grant store that can be trusted no longer grants
	// the add-on. Only that deletes: holds also answers "" for a fault that
	// passes, and a limit must survive one.
	revoked func(addonID string) bool

	mu     sync.Mutex
	limits map[string]entry
}

// Open reads the limits kept in the file path, if there is one. A damaged file
// holds no limit and is replaced by the next change; it never stops the start.
func Open(path string, holds func(addonID string) string, revoked func(addonID string) bool) *Manager {
	m := &Manager{path: path, holds: holds, revoked: revoked, limits: map[string]entry{}}
	limits, err := load(path)
	if err != nil {
		xlog.Warn("The user limits that add-ons set cannot be read and are not used", "error", err)
	}
	if limits != nil {
		m.limits = limits
	}
	return m
}

func load(path string) (map[string]entry, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, errors.New("not a readable regular file")
	}
	// #nosec G304 -- a fixed name under the configuration directory of this host.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var d document
	if json.NewDecoder(io.LimitReader(f, maxFile)).Decode(&d) != nil || d.Version != 1 {
		return nil, errors.New("it is not a user limit document")
	}
	for id, e := range d.Limits {
		if id == "" || e.Key == "" || e.Max < MinLimit || e.Max > MaxLimit {
			return nil, errors.New("it is not a user limit document")
		}
	}
	return d.Limits, nil
}

// Max is the lowest positive limit of all add-ons, or 0 when there is none.
func (m *Manager) Max() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	lowest := 0
	for _, e := range m.limits {
		if e.Max > 0 && (lowest == 0 || e.Max < lowest) {
			lowest = e.Max
		}
	}
	return lowest
}

// For is the limit this add-on set, or 0.
func (m *Manager) For(addonID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limits[addonID].Max
}

// Set records max as the limit of an add-on, for the package with this grant
// key.
func (m *Manager) Set(addonID, key string, max int) error {
	if max < MinLimit || max > MaxLimit {
		return ErrRange
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Asked under the lock that Sync takes: what the caller was allowed when
	// its call arrived may be gone with an uninstall or a revoke since.
	if key == "" || (m.holds != nil && m.holds(addonID) != key) {
		return ErrForbidden
	}
	if old, ok := m.limits[addonID]; ok && old.Key != key {
		return ErrForbidden
	}
	next := maps.Clone(m.limits)
	next[addonID] = entry{Key: key, Max: max}
	return m.commit(next)
}

// Clear removes the limit of an add-on. Clearing what is not there succeeds.
func (m *Manager) Clear(addonID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.limits[addonID]; !ok {
		return nil
	}
	next := maps.Clone(m.limits)
	delete(next, addonID)
	return m.commit(next)
}

// commit writes next, then makes it the limits in force. A limit that cannot
// be written is not set.
func (m *Manager) commit(next map[string]entry) error {
	if err := m.write(next); err != nil {
		return err
	}
	m.limits = next
	return nil
}

// write replaces the file in one rename, so a reader or a crash sees the old
// document or the new one.
func (m *Manager) write(limits map[string]entry) (err error) {
	if len(limits) == 0 {
		if err := os.Remove(m.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the user limit file: %w", err)
		}
		return nil
	}
	data, err := json.Marshal(document{Version: 1, Limits: limits})
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.path)
	if err = os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("user limit directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".userlimit-*")
	if err != nil {
		return fmt.Errorf("user limit file: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), m.path)
}

// removeIf deletes the limits of the add-ons that gone names. The caller holds
// mu. A limit that cannot be deleted from the file still stops counting.
func (m *Manager) removeIf(gone func(id string, e entry) bool) {
	next := maps.Clone(m.limits)
	for id, e := range m.limits {
		if gone(id, e) {
			delete(next, id)
		}
	}
	if len(next) == len(m.limits) {
		return
	}
	if err := m.write(next); err != nil {
		xlog.Warn("Could not remove the user limit of an add-on from its file", "error", err)
	}
	m.limits = next
}

// Sync follows the add-on journal. The limit of an add-on that is not
// installed or is disabled, that a package of another grant key set, or whose
// grant is revoked or denied, is deleted.
func (m *Manager) Sync(installed map[string]managedcreds.Installed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removeIf(func(id string, e entry) bool {
		in, ok := installed[id]
		return !ok || !in.Enabled || in.Key != e.Key || (m.revoked != nil && m.revoked(id))
	})
}

// Prune deletes the limit of an add-on whose grant is revoked or denied. It
// runs after a change of the grants.
func (m *Manager) Prune() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removeIf(func(id string, _ entry) bool { return m.revoked != nil && m.revoked(id) })
}
