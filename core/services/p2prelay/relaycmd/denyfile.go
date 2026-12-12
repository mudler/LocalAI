package relaycmd

import (
	"bufio"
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
// comments. The relay calls Tenants under its gate lock, so it must stay
// cheap: it returns a cached map and looks at the file at most once per
// interval, and only re-reads it when the modification time changed.
type DenyFile struct {
	path     string
	interval time.Duration
	now      func() time.Time

	mu      sync.Mutex
	checked time.Time
	mtime   time.Time
	tenants map[string]bool
}

// NewDenyFile reads path once. A missing or unreadable file is an error: the
// operator asked for the list, so starting without it would admit tenants
// they meant to refuse. now may be nil (time.Now).
func NewDenyFile(path string, interval time.Duration, now func() time.Time) (*DenyFile, error) {
	if now == nil {
		now = time.Now
	}
	d := &DenyFile{path: path, interval: interval, now: now}
	tenants, mtime, err := readDenyFile(path)
	if err != nil {
		return nil, err
	}
	d.tenants, d.mtime, d.checked = tenants, mtime, now()
	return d, nil
}

// Tenants returns the current list. The map is never changed after it is
// returned, so callers may keep it.
func (d *DenyFile) Tenants() map[string]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if now.Sub(d.checked) < d.interval {
		return d.tenants
	}
	d.checked = now
	fi, err := os.Stat(d.path)
	if err != nil {
		// Keep the last good list: a file that vanishes must not lift a ban.
		xlog.Warn("relay: deny file unreadable, keeping the last list", "path", d.path, "error", err)
		return d.tenants
	}
	if fi.ModTime().Equal(d.mtime) {
		return d.tenants
	}
	tenants, mtime, err := readDenyFile(d.path)
	if err != nil {
		xlog.Warn("relay: deny file reload failed, keeping the last list", "path", d.path, "error", err)
		return d.tenants
	}
	d.tenants, d.mtime = tenants, mtime
	xlog.Info("relay: deny file reloaded", "path", d.path, "tenants", len(tenants))
	return d.tenants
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
