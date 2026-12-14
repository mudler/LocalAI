package relaycmd

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// DenyReloadInterval is the longest a change of the deny file waits before
// the relay sees it.
const DenyReloadInterval = 30 * time.Second

// DenyFile serves the tenant ids of a deny file, one per line, with # for
// comments. The relay calls Tenants under its gate lock, so Tenants only
// returns the cached map; Watch looks at the file in the background and swaps
// the map when the file changed. A slow or hung file system then delays the
// reload, never the gate.
type DenyFile struct {
	path string

	mu      sync.RWMutex
	tenants map[string]bool

	// mtime and failing belong to the Watch loop.
	mtime   time.Time
	failing bool
}

// NewDenyFile reads path once. A missing or unreadable file is an error: the
// operator asked for the list, so starting without it would admit tenants
// they meant to refuse.
func NewDenyFile(path string) (*DenyFile, error) {
	tenants, mtime, err := readDenyFile(path)
	if err != nil {
		return nil, err
	}
	return &DenyFile{path: path, tenants: tenants, mtime: mtime}, nil
}

// Tenants returns the current list. The map is never changed after it is
// returned, so callers may keep it.
func (d *DenyFile) Tenants() map[string]bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.tenants
}

// Watch re-reads the file every interval when its modification time changed,
// until ctx ends. Run it in one goroutine.
func (d *DenyFile) Watch(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.reload()
		}
	}
}

func (d *DenyFile) reload() {
	fi, err := os.Stat(d.path)
	if err == nil && fi.ModTime().Equal(d.mtime) {
		return
	}
	var tenants map[string]bool
	var mtime time.Time
	if err == nil {
		tenants, mtime, err = readDenyFile(d.path)
	}
	if err != nil {
		// Keep the last good list: a file that vanishes must not lift a ban.
		// Warn once until a read works again.
		if !d.failing {
			xlog.Warn("relay: deny file unreadable, keeping the last list", "path", d.path, "error", err)
		}
		d.failing = true
		return
	}
	d.failing, d.mtime = false, mtime
	d.mu.Lock()
	d.tenants = tenants
	d.mu.Unlock()
	xlog.Info("relay: deny file reloaded", "path", d.path, "tenants", len(tenants))
}

func readDenyFile(path string) (map[string]bool, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read deny file: %w", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read deny file: %w", err)
	}
	out := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out[line] = true
	}
	if err := sc.Err(); err != nil {
		return nil, time.Time{}, fmt.Errorf("read deny file: %w", err)
	}
	return out, fi.ModTime(), nil
}
