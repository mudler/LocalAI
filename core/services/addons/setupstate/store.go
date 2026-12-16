// SPDX-License-Identifier: MIT

// Package setupstate keeps whether the setup of the add-on that holds the
// setup page is done. Until it is, the UI sends an administrator there.
package setupstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/xlog"
)

var (
	// ErrForbidden is a call by a package that may not hold the setup page.
	ErrForbidden = errors.New("this add-on may not change the setup state")
	// ErrHeld is a call while another add-on holds the setup page.
	ErrHeld = errors.New("another add-on holds the setup page")
)

// maxFile bounds what is read: one short entry per add-on.
const maxFile = 64 << 10

// document names the add-ons whose setup is done, each with the grant key of
// the package that said so. What is not named is pending.
type document struct {
	Version   int               `json:"version"`
	Completed map[string]string `json:"completed"`
}

// Source is what the host knows of an add-on, asked at every read.
type Source struct {
	// Key is the grant key of the installed package of an add-on that holds a
	// setup. operation now, or "".
	Key func(addonID string) string
	// Page is the setup page that the manifest of the package declares, or "".
	Page func(addonID string) string
	// ApprovedAt is when a person approved the grant, zero when unknown.
	ApprovedAt func(addonID string) time.Time
	// Revoked reports that a grant store that can be trusted no longer grants
	// the add-on. Only that deletes: Key also answers "" for a fault that
	// passes.
	Revoked func(addonID string) bool
}

// Status is the holder of the setup page and its state.
type Status struct {
	AddonID string
	Page    string
	Pending bool
}

// Manager owns the setup state of one process.
type Manager struct {
	path   string
	source Source
	order  []string

	mu        sync.Mutex
	completed map[string]string
	installed map[string]managedcreds.Installed
}

// Open reads the state kept in the file path, if there is one. A damaged file
// reads as nothing done, which an administrator can pass; it never stops the
// start, and it is replaced by the next change.
func Open(path string, source Source, preinstallOrder []string) *Manager {
	m := &Manager{path: path, source: source, order: slices.Clone(preinstallOrder), completed: map[string]string{}}
	completed, err := load(path)
	if err != nil {
		xlog.Warn("The setup state of add-ons cannot be read, so setup counts as not done", "error", err)
	}
	maps.Copy(m.completed, completed)
	return m
}

func load(path string) (map[string]string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, errors.New("not a readable regular file")
	}
	// #nosec G304 -- a fixed name under the data directory of this host.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var d document
	if json.NewDecoder(io.LimitReader(f, maxFile)).Decode(&d) != nil || d.Version != 1 {
		return nil, errors.New("it is not a setup state document")
	}
	return d.Completed, nil
}

// holder picks the one add-on that holds the setup page: of those whose
// package holds the grant and declares a page, the first of the preinstall
// file, else the one approved first (then by ID). One that is off is passed
// over while another is on, and still named when none is, so the UI can say
// that the setup cannot open. The caller holds mu.
func (m *Manager) holder() (id, key, page string) {
	var all, on []string
	for addonID, in := range m.installed {
		if m.source.Key(addonID) == "" || m.source.Page(addonID) == "" {
			continue
		}
		all = append(all, addonID)
		if in.Enabled {
			on = append(on, addonID)
		}
	}
	if len(on) > 0 {
		all = on
	}
	if len(all) == 0 {
		return "", "", ""
	}
	rank := func(id string) int {
		if i := slices.Index(m.order, id); i >= 0 {
			return i
		}
		return len(m.order)
	}
	id = slices.MinFunc(all, func(a, b string) int {
		if c := rank(a) - rank(b); c != 0 {
			return c
		}
		x, y := m.source.ApprovedAt(a), m.source.ApprovedAt(b)
		// An approval with no time comes after those that have one.
		if x.IsZero() != y.IsZero() {
			if x.IsZero() {
				return 1
			}
			return -1
		}
		if c := x.Compare(y); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return id, m.source.Key(id), m.source.Page(id)
}

// Status answers who holds the setup page now, if anyone.
func (m *Manager) Status() (Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, key, page := m.holder()
	if id == "" {
		return Status{}, false
	}
	return Status{AddonID: id, Page: page, Pending: m.completed[id] != key}, true
}

// check refuses a caller that does not hold the setup page. It is asked under
// the lock that Sync takes: what the caller was allowed when its call arrived
// may be gone with an uninstall or a revoke since.
func (m *Manager) check(addonID, key string) error {
	if key == "" || m.source.Key(addonID) != key || m.source.Page(addonID) == "" {
		return ErrForbidden
	}
	if id, _, _ := m.holder(); id != addonID {
		return ErrHeld
	}
	return nil
}

// Complete records that the setup of this package is done.
func (m *Manager) Complete(addonID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.check(addonID, key); err != nil {
		return err
	}
	next := maps.Clone(m.completed)
	next[addonID] = key
	return m.commit(next)
}

// Reopen sets the setup pending again.
func (m *Manager) Reopen(addonID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.check(addonID, key); err != nil {
		return err
	}
	next := maps.Clone(m.completed)
	delete(next, addonID)
	return m.commit(next)
}

// commit writes next and then makes it the state in force. The caller holds mu.
func (m *Manager) commit(next map[string]string) (err error) {
	data, err := json.Marshal(document{Version: 1, Completed: next})
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.path)
	if err = os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("setup state directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".addon-setup-*")
	if err != nil {
		return fmt.Errorf("setup state file: %w", err)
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
	if err = os.Rename(f.Name(), m.path); err != nil {
		return err
	}
	m.completed = next
	return nil
}

// forget drops the entries that gone names. The caller holds mu.
func (m *Manager) forget(gone func(addonID, key string) bool) {
	next := maps.Clone(m.completed)
	maps.DeleteFunc(next, gone)
	if len(next) == len(m.completed) {
		return
	}
	if err := m.commit(next); err != nil {
		// Not shown as done any more even though the file still says so.
		m.completed = next
		xlog.Warn("Could not remove the setup state of an add-on", "error", err)
	}
}

// Sync follows the add-on journal. The state of an add-on that is not
// installed, that a package of another grant key replaced, or whose grant is
// revoked or denied, is deleted. Turning an add-on off keeps it.
func (m *Manager) Sync(installed map[string]managedcreds.Installed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.installed = maps.Clone(installed)
	m.forget(func(addonID, key string) bool {
		in, ok := installed[addonID]
		return !ok || in.Key != key || m.source.Revoked(addonID)
	})
}

// Prune deletes the state of an add-on whose grant is revoked or denied. It
// runs after a change of the grants.
func (m *Manager) Prune() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forget(func(addonID, _ string) bool { return m.source.Revoked(addonID) })
}
