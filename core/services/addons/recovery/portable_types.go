// SPDX-License-Identifier: MIT
package recovery

import (
	"context"
	"encoding/json"
)

// Local backup and upgrade callers need only PolicyPort. Portable recovery
// also needs a non-destructive export hold and exact transactional rollback.
type portablePolicy interface {
	PolicyPort
	// HoldExport drains writers without invalidating proposals.
	HoldExport(ctx context.Context, addonID string) (func(), error)
	// CaptureRollback and Rollback exchange only local, exact destination
	// records. Never supply these methods with data from a portable archive.
	CaptureRollback(addonID string) ([]byte, error)
	Rollback(addonID string, prior []byte) error
}

// BindingResult keeps credential material separate from public preview fields.
// Data travels only inside the encrypted archive or the owner process.
type BindingResult struct {
	Data                                                  json.RawMessage
	Users, Agents, Conflicts, Blockers, Omissions, Paused []string
}

type BindingHandler func(ctx context.Context, action string, ids []string, data json.RawMessage, users, agents map[string]string, restoreID string) (BindingResult, error)

type PortableRequest struct {
	OperationID   string            `json:"operationId"`
	IDs           []string          `json:"ids,omitempty"`
	Passphrase    string            `json:"passphrase,omitempty"`
	Archive       []byte            `json:"archive,omitempty"`
	Users         map[string]string `json:"users,omitempty"`
	Agents        map[string]string `json:"agents,omitempty"`
	Replace       bool              `json:"replace,omitempty"`
	SourceStopped bool              `json:"source_stopped,omitempty"`
	RestoreID     string            `json:"restore_id,omitempty"`
}

type PortableAddon struct {
	ID           string   `json:"id"`
	Version      string   `json:"version"`
	Format       string   `json:"format"`
	Dependencies []string `json:"dependencies,omitempty"`
	Omissions    []string `json:"omissions,omitempty"`
	Unsupported  string   `json:"unsupported,omitempty"`
}

type Handoff struct {
	RestoreID string   `json:"restore_id"`
	Paused    []string `json:"paused,omitempty"`
}

type PortableResult struct {
	Handoff
	Addons    []PortableAddon `json:"addons,omitempty"`
	Users     []string        `json:"users,omitempty"`
	Agents    []string        `json:"agents,omitempty"`
	Conflicts []string        `json:"conflicts,omitempty"`
	Blockers  []string        `json:"blockers,omitempty"`
	Omissions []string        `json:"omissions,omitempty"`
	Handoffs  []Handoff       `json:"handoffs,omitempty"`
	Archive   []byte          `json:"archive,omitempty"`
}
