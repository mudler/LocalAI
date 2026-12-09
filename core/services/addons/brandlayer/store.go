// SPDX-License-Identifier: MIT
package brandlayer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/xlog"
)

// layerFile is the one file of the layer. Its name and its place are fixed by
// the host, and it holds the images too, so that one rename replaces all.
const layerFile = "layer.json"

// maxFile bounds what is read: three images in base64 and the text.
const maxFile = 3*(MaxAssetBytes*4/3+4) + 64<<10

type document struct {
	Version int    `json:"version"`
	AddonID string `json:"addon"`
	// Key is the grant key of the package that set the layer.
	Key string `json:"key"`
	Layer
}

// Manager owns the layer of one process. One add-on holds the branding at a
// time: of those whose package may brand now, the first of the preinstall
// file; an add-on the file does not list comes after those it lists, in the
// order of the IDs.
type Manager struct {
	path string
	// holds answers the key of the package of an add-on that may brand now,
	// or "". It is asked at every read, so a revoke needs no other step.
	holds func(addonID string) string
	// revoked reports that a grant store that can be trusted no longer
	// grants the add-on. Only that deletes: holds also answers "" for a fault
	// that passes, and the layer must survive one.
	revoked func(addonID string) bool
	order   []string

	mu        sync.Mutex
	doc       *document
	view      View
	installed []string
	// synced is set by the first Sync. Until then the layer file is loaded
	// but the add-on journal is not known, so holds answers "" and
	// BrandingLayer says there is no layer.
	synced bool
}

// Open reads the layer kept under dir, if there is one. A damaged file shows
// nothing and is replaced by the next set; it never stops the start.
func Open(dir string, holds func(addonID string) string, revoked func(addonID string) bool, preinstallOrder []string) *Manager {
	m := &Manager{path: filepath.Join(dir, layerFile), holds: holds, revoked: revoked, order: slices.Clone(preinstallOrder)}
	doc, err := m.load()
	if err != nil {
		xlog.Warn("The branding an add-on set cannot be read and is not shown", "error", err)
	}
	m.use(doc)
	return m
}

func (m *Manager) load() (*document, error) {
	info, err := os.Lstat(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, errors.New("not a readable regular file")
	}
	// #nosec G304 -- a fixed name under the configuration directory of this host.
	f, err := os.Open(m.path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var d document
	// The decoder can quote values of the add-on: its text is dropped.
	if json.NewDecoder(io.LimitReader(f, maxFile)).Decode(&d) != nil || d.Version != 1 || d.AddonID == "" || d.Key == "" {
		return nil, errors.New("it is not a branding document")
	}
	if err := d.Check(); err != nil {
		return nil, err
	}
	return &d, nil
}

// use makes doc the layer in force. The caller holds mu, or is Open.
func (m *Manager) use(doc *document) {
	m.doc, m.view = doc, View{}
	if doc == nil {
		return
	}
	m.view = View{InstanceName: doc.Name, InstanceTagline: doc.Tagline,
		AccentLight: doc.AccentLight, AccentDark: doc.AccentDark, Assets: map[string]ViewAsset{}}
	for kind, a := range doc.Assets {
		m.view.Assets[kind] = ViewAsset{ContentType: a.MediaType, Version: AssetVersion(a.Data), Data: a.Data}
	}
}

// Synced reports whether Sync has run at least once. Before that, an answer of
// "no layer" only means that the add-on journal is not known yet.
func (m *Manager) Synced() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.synced
}

// outranked reports whether another add-on that may brand comes before addonID.
// The caller holds mu.
func (m *Manager) outranked(addonID string) bool {
	rank := slices.Index(m.order, addonID)
	before := m.order
	if rank >= 0 {
		before = m.order[:rank]
	}
	if slices.ContainsFunc(before, func(id string) bool { return m.holds(id) != "" }) {
		return true
	}
	return rank < 0 && slices.ContainsFunc(m.installed, func(id string) bool {
		return id < addonID && !slices.Contains(m.order, id) && m.holds(id) != ""
	})
}

// BrandingLayer answers the layer to show now, if any.
func (m *Manager) BrandingLayer() (View, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.doc == nil || m.holds(m.doc.AddonID) != m.doc.Key || m.outranked(m.doc.AddonID) {
		return View{}, false
	}
	return m.view, true
}

// Set replaces the layer with l, for the package with this grant key.
func (m *Manager) Set(addonID, key string, l Layer) error {
	if err := l.Check(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Asked under the lock that Sync takes: what the caller was allowed when
	// its call arrived may be gone with an uninstall or a revoke since.
	if key == "" || m.holds(addonID) != key {
		return ErrForbidden
	}
	if m.outranked(addonID) {
		return ErrHeld
	}
	doc := &document{Version: 1, AddonID: addonID, Key: key, Layer: l}
	if err := m.write(doc); err != nil {
		return err
	}
	m.use(doc)
	return nil
}

// write replaces the file in one rename, so a reader or a crash sees the old
// layer or the new one.
func (m *Manager) write(doc *document) (err error) {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.path)
	if err = os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("branding directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".layer-*")
	if err != nil {
		return fmt.Errorf("branding file: %w", err)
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

// Clear removes the layer of an add-on, and a damaged file. The layer of
// another add-on stays. Clearing what is not there succeeds.
func (m *Manager) Clear(addonID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.doc != nil && m.doc.AddonID != addonID {
		return nil
	}
	return m.remove()
}

// remove deletes the file; the caller holds mu. The layer stops showing also
// when the file cannot be removed: the next Sync tries again after a restart,
// and a package that may not brand is never shown anyway.
func (m *Manager) remove() error {
	m.use(nil)
	if err := os.Remove(m.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the branding file: %w", err)
	}
	return nil
}

func (m *Manager) removeIf(gone func(*document) bool) {
	if m.doc == nil || !gone(m.doc) {
		return
	}
	if err := m.remove(); err != nil {
		xlog.Warn("Could not remove the branding of an add-on", "error", err)
	}
}

// Sync follows the add-on journal. The layer of an add-on that is not
// installed or is disabled, that a package of another grant key set, or whose
// grant is revoked or denied, is deleted.
func (m *Manager) Sync(installed map[string]managedcreds.Installed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.synced = true
	m.installed = m.installed[:0]
	for id := range installed {
		m.installed = append(m.installed, id)
	}
	m.removeIf(func(d *document) bool {
		in, ok := installed[d.AddonID]
		return !ok || !in.Enabled || in.Key != d.Key || m.revoked(d.AddonID)
	})
}

// Prune deletes the layer of an add-on whose grant is revoked or denied. It
// runs after a change of the grants.
func (m *Manager) Prune() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removeIf(func(d *document) bool { return m.revoked(d.AddonID) })
}
