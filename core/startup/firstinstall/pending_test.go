// SPDX-License-Identifier: MIT
//go:build linux || darwin || windows

package firstinstall

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRetryBeforeOwnerCommit(t *testing.T) {
	root := t.TempDir()
	data, config := filepath.Join(root, "data"), filepath.Join(root, "configuration")
	if !Prepare(data, config) {
		t.Fatal("creator did not publish pending provenance")
	}
	// The first process exits before opening its owner settings. Even if it
	// created configuration or add-on directories, the next start can retry.
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(data, "addons"), 0700); err != nil {
		t.Fatal(err)
	}
	if !Prepare(data, config) {
		t.Fatal("retry lost pending provenance")
	}
	if Prepare(data, config+"2") {
		t.Fatal("claim accepted for another configuration root")
	}
	if err := Finish(data, config); err != nil {
		t.Fatal(err)
	}
	if Prepare(data, config) {
		t.Fatal("committed claim replayed")
	}
}

func TestLegacyRootCannotBeClaimed(t *testing.T) {
	root := t.TempDir()
	data, config := filepath.Join(root, "data"), filepath.Join(root, "configuration")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	if Prepare(data, config) {
		t.Fatal("empty existing data directory accepted")
	}
	// Exercise the no-replace boundary, not just Prepare's earlier Lstat.
	if err := publish(t.TempDir(), data); err == nil {
		t.Fatal("replaced an existing empty directory")
	}
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if Prepare(data+"2", config) || Prepare("", config) || Prepare(data, "") {
		t.Fatal("ambiguous install accepted")
	}
}

func TestInvalidPendingRecord(t *testing.T) {
	for _, kind := range []string{"file", "symlink", "config copy", "nonempty", "permissions"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			data, config := filepath.Join(root, "data"), filepath.Join(root, "configuration")
			if !Prepare(data, config) {
				t.Fatal("could not create fixture")
			}
			m := filepath.Join(data, marker(data, config))
			var err error
			switch kind {
			case "file":
				if err = os.Remove(m); err == nil {
					err = os.WriteFile(m, nil, 0600)
				}
			case "symlink":
				if err = os.Remove(m); err == nil {
					err = os.Symlink(data, m)
					if err != nil && runtime.GOOS == "windows" {
						t.Skip("requires symbolic link privilege")
					}
				}
			case "config copy":
				config += "-other"
			case "nonempty":
				err = os.WriteFile(filepath.Join(m, "unexpected"), nil, 0600)
			case "permissions":
				if runtime.GOOS == "windows" {
					t.Skip("Unix mode bits")
				}
				err = os.Chmod(m, 0777)
			}
			if err != nil {
				t.Fatal(err)
			}
			if Prepare(data, config) {
				t.Fatal("accepted invalid provenance")
			}
		})
	}
}

func TestConcurrentPrepare(t *testing.T) {
	root := t.TempDir()
	data, config := filepath.Join(root, "data"), filepath.Join(root, "configuration")
	start := make(chan struct{})
	claims := make(chan bool, 8)
	for range cap(claims) {
		go func() { <-start; claims <- Prepare(data, config) }()
	}
	close(start)
	// The first owner to obtain the independent owner lock must see the same
	// provenance, regardless of which process won the directory rename.
	for range cap(claims) {
		if !<-claims {
			t.Fatal("partial or missing claim during concurrent starts")
		}
	}
}
