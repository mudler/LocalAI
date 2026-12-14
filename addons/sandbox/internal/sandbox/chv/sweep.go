//go:build unix

package chv

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var (
	sweptMu sync.Mutex
	// swept holds, per StateDir, the folder that this process keeps locked.
	// It stays open until the process exits, so another process never sweeps
	// the folders of this one. The lock is on the folder itself, so StateDir
	// holds session folders only.
	swept = map[string]*os.File{}
)

// sweepOnce removes the session folders that an earlier process left in
// stateDir. A VM gets SIGKILL when the process that started it dies, so these
// folders have no running guest. The sweep runs at most once per stateDir in
// a process, because later backends over the same folder (a probe of the
// add-on status, a switch back to KVM) share it with sandboxes that are still
// in use. It is skipped while another process holds the folder.
func sweepOnce(stateDir string) error {
	sweptMu.Lock()
	defer sweptMu.Unlock()
	if _, ok := swept[stateDir]; ok {
		return nil
	}
	f, err := os.Open(stateDir) // #nosec G304 -- a path the add-on builds under its own data or state folder
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			log.Printf("chv: StateDir %q is in use by another process, not removing old sandboxes", stateDir)
			return nil
		}
		return fmt.Errorf("chv: lock %q: %w", stateDir, err)
	}
	swept[stateDir] = f
	ents, err := os.ReadDir(stateDir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !e.IsDir() || !validID(e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(stateDir, e.Name())); err != nil {
			log.Printf("chv: cannot remove the old folder %s: %v", e.Name(), err)
		}
	}
	return nil
}

// validID reports whether name looks like a session folder made by newID, so
// that the sweep never touches another folder.
func validID(name string) bool {
	if len(name) != 12 {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

// ownsState reports whether this process holds the lock of stateDir.
func ownsState(stateDir string) bool {
	sweptMu.Lock()
	defer sweptMu.Unlock()
	_, ok := swept[stateDir]
	return ok
}
