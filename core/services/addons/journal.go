// SPDX-License-Identifier: MIT
package addons

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/atomicfile"
)

type journalOperation struct {
	ManualApproval *packages.ManualApproval `json:"manualApproval,omitempty"`
	// Move records an administrator's move of data to a library source.
	Move *SourceMoveRecord `json:"move,omitempty"`
	// Populated only after a signed staged package passed operator approval.
	FixedSources json.RawMessage `json:",omitempty"`
	Async        bool
	Command      LifecycleCommand
	Actor        contract.Actor
	Status       OperationStatus
	Next         *Status
	// StartedAt is when the owner accepted the operation, RFC 3339 in UTC.
	// Empty for an operation recorded before the field.
	StartedAt string `json:",omitempty"`
}
type journal struct {
	ManualOutcomes map[string]manualOutcomeLink `json:"manualOutcomes,omitempty"`
	Version        int
	Addons         map[string]Status
	Operations     map[string]journalOperation
}

// Each transition replaces one complete snapshot. File and directory fsyncs
// make the journal's state and operation receipt a single durability boundary.
func durableWrite(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".journal-")
	if e != nil {
		return e
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer func() { _ = d.Close() }()
	return atomicfile.SyncDirTolerant(d)
}
func (m *Manager) persist(phase string) error {
	return m.persistWithRelease(phase, nil)
}

func (m *Manager) persistWithRelease(phase string, release func()) error {
	err := m.writeJournal()
	if release != nil {
		release()
	}
	if err == nil {
		err = m.afterJournal(phase)
	}
	m.refreshUpgradeViews()
	m.refreshReadView()
	return err
}
func (m *Manager) persistJournal(phase string) error {
	if err := m.writeJournal(); err != nil {
		return err
	}
	return m.afterJournal(phase)
}

func (m *Manager) writeJournal() error {
	// Stamp the read-only retention window in the same durable snapshot as
	// the first terminal phase, including transitions made by Reconcile.
	now := time.Now()
	for k, l := range m.journal.ManualOutcomes {
		if l.OperationID != "" && l.Until.IsZero() {
			switch lifecyclePhase(m.journal.Operations[l.OperationID].Status.Phase) {
			case lifecycleCompleted, lifecycleFailed:
				l.Until = now.Add(manualOutcomeTTL)
				m.journal.ManualOutcomes[k] = l
			}
		}
	}
	b, e := json.Marshal(m.journal)
	if e == nil {
		e = durableWrite(filepath.Join(m.config.Root, "journal.json"), b)
	}
	if e != nil {
		m.uncertain = true
		return e
	}
	return nil
}
func (m *Manager) afterJournal(phase string) error {
	if m.boundary != nil {
		if e := m.boundary(phase); e != nil {
			m.uncertain = true
			return e
		}
	}
	return nil
}
func (m *Manager) load() error {
	b, e := os.ReadFile(filepath.Join(m.config.Root, "journal.json"))
	if os.IsNotExist(e) {
		m.journal = journal{Version: 1, Addons: map[string]Status{}, Operations: map[string]journalOperation{}}
		return nil
	}
	if e != nil {
		return e
	}
	var j journal
	if e = json.Unmarshal(b, &j); e != nil {
		return e
	}
	if j.Version != 1 || j.Addons == nil || j.Operations == nil {
		return ErrConfiguration
	}
	m.journal = j
	m.rebuildCompleted()
	return nil
}
func copyStatus(s Status) Status {
	b, _ := json.Marshal(s)
	var out Status
	_ = json.Unmarshal(b, &out)
	return out
}
