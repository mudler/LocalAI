// SPDX-License-Identifier: MIT

package contract

import (
	"errors"
	"slices"
	"strings"
)

const ReplicationFeatureLevel uint64 = 44

// ReplicaDataset splits a subtree out of an add-on's default dataset. Each
// means one dataset per immediate child folder, for example one per tenant.
// The host always controls the root, transport, schedules and credentials.
type ReplicaDataset struct {
	ID          string              `json:"id"`
	Path        string              `json:"path"`
	Blobs       []string            `json:"blobs,omitempty"`
	Each        bool                `json:"each,omitempty"`
	Optional    bool                `json:"optional,omitempty"`
	JSON        bool                `json:"json,omitempty"`
	Attachments *ReplicaAttachments `json:"attachments,omitempty"`
}

// ReplicaAttachments ties one SQLite file to the blobs it references.
// Both paths are relative to the group. Rows store a filename and SHA-256.
type ReplicaAttachments struct {
	Database  string `json:"database"`
	Directory string `json:"directory"`
	Table     string `json:"table"`
	Filename  string `json:"filename"`
	SHA256    string `json:"sha256"`
}

func (d *DataSettings) ValidateReplication() error {
	invalid := errors.New("invalid data.replication declaration")
	if d == nil {
		return nil
	}
	if len(d.Replication) > 16 {
		return invalid
	}
	used := map[string]bool{}
	paths := append([]string{"exports", "tmp"}, d.Cache...)
	for _, g := range d.Replication {
		if !ValidName(g.ID) || used[g.ID] || !ValidDataPath(g.Path) {
			return invalid
		}
		used[g.ID] = true
		for _, p := range paths {
			if g.Path == p || strings.HasPrefix(g.Path, p+"/") || strings.HasPrefix(p, g.Path+"/") {
				return invalid
			}
		}
		paths = append(paths, g.Path)
		if len(g.Blobs) > 16 || (g.Each && len(g.Blobs) > 0) {
			return invalid
		}
		for _, blob := range g.Blobs {
			if !ValidDataPath(blob) {
				return invalid
			}
			for _, p := range paths {
				// An explicit opaque tree may have its own staging cache.
				// That subfolder remains excluded when the tree moves groups.
				if blob == p || strings.HasPrefix(blob, p+"/") || (strings.HasPrefix(p, blob+"/") && !slices.Contains(d.Cache, p)) {
					return invalid
				}
			}
			paths = append(paths, blob)
		}
		if a := g.Attachments; a != nil {
			if !ValidDataPath(a.Database) || !ValidDataPath(a.Directory) || a.Database == a.Directory || strings.HasPrefix(a.Database, a.Directory+"/") || strings.HasPrefix(a.Directory, a.Database+"/") || !sqlName.MatchString(a.Table) || strings.HasPrefix(strings.ToLower(a.Table), "sqlite_") || !sqlName.MatchString(a.Filename) || !sqlName.MatchString(a.SHA256) {
				return invalid
			}
		}
	}
	return nil
}
