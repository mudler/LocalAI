// SPDX-License-Identifier: MIT
// Package firstinstall records that the local server, rather than a legacy
// installation or an administrator, created a data root.
package firstinstall

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/LocalAI/pkg/fsperm"
)

// A private, empty directory is the record; no untrusted file is opened.
// Bind it to both paths so a restored/copied tree or a change of config root
// doesn't establish provenance for a different installation.
func marker(data, config string) string {
	return fmt.Sprintf(".localai-first-install-v1-%x", sha256.Sum256([]byte(data+"\x00"+config)))
}

// Prepare publishes a data root and its pending record together, before TLS
// or the owner carrier can create the root. Never replace an existing root,
// including an empty one. Failed staging leaves no ambiguous data root.
func Prepare(data, config string) bool {
	if !filepath.IsAbs(data) || !filepath.IsAbs(config) {
		return false
	}
	if _, err := os.Lstat(data); !os.IsNotExist(err) {
		return Pending(data, config)
	}
	if _, err := os.Lstat(config); !os.IsNotExist(err) {
		return false
	}
	parent := filepath.Dir(data)
	if err := os.MkdirAll(parent, 0750); err != nil {
		return false
	}
	stage, err := os.MkdirTemp(parent, ".localai-data-*")
	if err != nil {
		return false
	}
	// Remove only our two empty directories on failure; never recurse into
	// a name that another process might have reused after the rename.
	defer os.Remove(stage)
	defer os.Remove(filepath.Join(stage, marker(data, config)))
	if err := fsperm.Restrict(stage); err != nil {
		return false
	}
	if err := fsperm.MkdirAll(filepath.Join(stage, marker(data, config))); err != nil {
		return false
	}
	if err := syncDir(stage); err != nil {
		return false
	}
	if err := publish(stage, data); err != nil {
		return Pending(data, config)
	}
	return syncDir(parent) == nil && Pending(data, config)
}

// Pending is checked again under the owner storage guard.
func Pending(data, config string) bool {
	if !filepath.IsAbs(data) || !filepath.IsAbs(config) {
		return false
	}
	for _, path := range []string{data, filepath.Join(data, marker(data, config))} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || !ownedDirectory(path, info) || fsperm.Check(path) != nil {
			return false
		}
	}
	d, err := os.Open(filepath.Join(data, marker(data, config)))
	if err != nil {
		return false
	}
	defer d.Close()
	_, err = d.Readdirnames(1)
	return err == io.EOF
}

// Finish runs after the authoritative owner document has been persisted. A
// crash before this point leaves a retryable claim; after it, Open always
// prefers the document (including its original migration source).
func Finish(data, config string) error {
	if err := os.Remove(filepath.Join(data, marker(data, config))); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return syncDir(data)
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return atomicfile.SyncDirTolerant(d)
}
