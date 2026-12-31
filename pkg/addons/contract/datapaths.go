// SPDX-License-Identifier: MIT
package contract

import (
	"fmt"
	"strings"
)

// DataFeatureLevel is the feature level of the data settings of a manifest
// (data.cache).
const DataFeatureLevel uint64 = 20

// DataSettings describes the add-on's data directory to the host (feature
// level 20).
type DataSettings struct {
	Replication []ReplicaDataset `json:"replication,omitempty"`
	Portable    *PortableData    `json:"portable,omitempty"`
	// Cache names folders of the data directory that hold only files the
	// add-on can make again, such as downloaded images or programs it
	// copies from its package. A backup leaves them out, and a restore gives
	// them back empty, so the add-on must cope with an empty folder. Each is
	// a clean relative path; see ValidDataPath.
	Cache []string `json:"cache,omitempty"`
}

// MaxCachePaths bounds data.cache.
const MaxCachePaths = 16

// MaxDataPathBytes bounds one path of data.cache.
const MaxDataPathBytes = 256

// CachePaths returns the declared cache folders. A nil DataSettings has none.
func (d *DataSettings) CachePaths() []string {
	if d == nil {
		return nil
	}
	return d.Cache
}

// ValidDataPath reports whether p is a clean, portable path relative to the
// data directory: slash-separated ASCII, no empty, "." or ".." segment, no
// leading or trailing slash. The check is lexical; the host never follows a
// symbolic link when it acts on the path.
func ValidDataPath(p string) bool {
	if len(p) > MaxDataPathBytes || !relativePath(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// validate checks the declared paths: each valid, none twice, and none inside
// another, so that one folder has one meaning.
func (d *DataSettings) validate() error {
	if d == nil {
		return nil
	}
	if err := d.ValidateReplication(); err != nil {
		return err
	}
	if d.Portable != nil {
		if err := d.Portable.Validate(); err != nil {
			return err
		}
	}
	if len(d.Cache) > MaxCachePaths {
		return fmt.Errorf("invalid data.cache: at most %d folders", MaxCachePaths)
	}
	for i, p := range d.Cache {
		if !ValidDataPath(p) {
			return fmt.Errorf("invalid data.cache path %q", p)
		}
		for _, q := range d.Cache[:i] {
			if p == q || strings.HasPrefix(p, q+"/") || strings.HasPrefix(q, p+"/") {
				return fmt.Errorf("invalid data.cache: %q and %q overlap", q, p)
			}
		}
	}
	return nil
}
