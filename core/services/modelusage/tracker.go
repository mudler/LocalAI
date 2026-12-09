// Package modelusage remembers when each installed model was last used.
//
// LocalAI only adds model files to disk. Anything that wants to free space by
// removing the least recently used models needs a "last used" time that
// survives a restart, and the loader keeps only an in-memory one for the
// models that are loaded right now. This package keeps the durable one.
//
// Touch is on the request path, so it only updates a map. A background loop
// writes the map to one small JSON file in the models directory every
// flush interval, and once more when the tracker is closed.
//
// State scope (see .agents/distributed-state.md): per-instance. Each frontend
// records the requests it serves in the file of its own models directory. When
// several frontends share one models directory, a flush merges the file on disk
// into the in-memory map first (newest time wins per model), so one frontend
// does not erase the entries of another. Worker nodes do not serve the API and
// do not record usage.
package modelusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// FileName is the name of the usage file inside the models directory. It
// starts with a dot and ends in .json, so the model scan and the model
// configuration loader both skip it.
const FileName = ".localai-model-usage.json"

// DefaultFlushInterval is how often the background loop writes dirty state.
const DefaultFlushInterval = 30 * time.Second

const fileVersion = 1

// Tracker records and returns the last use time of models. Another store
// (for example a database table) can replace the file implementation by
// satisfying this interface.
type Tracker interface {
	// Touch records that the model was used now. It must not block.
	Touch(modelName string)
	// LastUsed returns the last use time. When nothing was recorded, it
	// returns the install time of the model, or the zero time when the model
	// is not on disk.
	LastUsed(modelName string) time.Time
	// Forget drops the record of a model, for example after its deletion.
	Forget(modelName string)
	// Flush writes pending changes to the store.
	Flush() error
}

type fileFormat struct {
	Version int                  `json:"version"`
	Models  map[string]time.Time `json:"models"`
}

// FileTracker is a Tracker that keeps its state in a JSON file in the models
// directory. It is safe for concurrent use.
type FileTracker struct {
	dir      string
	path     string
	interval time.Duration
	now      func() time.Time

	mu      sync.Mutex
	used    map[string]time.Time
	dirty   bool
	deleted map[string]struct{} // forgotten since the last flush

	flushMu sync.Mutex // serialises flushes

	stop     chan struct{}
	done     chan struct{}
	startMu  sync.Mutex
	started  bool
	stopOnce sync.Once
}

// Option configures a FileTracker.
type Option func(*FileTracker)

// WithFlushInterval sets how often the background loop flushes.
func WithFlushInterval(d time.Duration) Option {
	return func(t *FileTracker) {
		if d > 0 {
			t.interval = d
		}
	}
}

// WithClock replaces the time source. It is meant for tests.
func WithClock(now func() time.Time) Option {
	return func(t *FileTracker) { t.now = now }
}

// NewFileTracker loads the usage file of modelsPath. A missing file gives an
// empty tracker. A file that cannot be read or parsed is logged and ignored:
// losing usage history must never stop LocalAI from starting.
func NewFileTracker(modelsPath string, opts ...Option) *FileTracker {
	t := &FileTracker{
		dir:      modelsPath,
		path:     filepath.Join(modelsPath, FileName),
		interval: DefaultFlushInterval,
		now:      time.Now,
		used:     map[string]time.Time{},
		deleted:  map[string]struct{}{},
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	for _, o := range opts {
		o(t)
	}
	if m, err := t.readFile(); err != nil {
		xlog.Warn("Ignoring the model usage file", "path", t.path, "error", err)
	} else {
		t.used = m
	}
	return t
}

// Touch records that modelName was used now.
func (t *FileTracker) Touch(modelName string) {
	if modelName == "" {
		return
	}
	now := t.now()
	t.mu.Lock()
	t.used[modelName] = now
	delete(t.deleted, modelName)
	t.dirty = true
	t.mu.Unlock()
}

// LastUsed returns the recorded time, or the install time when there is none.
func (t *FileTracker) LastUsed(modelName string) time.Time {
	t.mu.Lock()
	ts, ok := t.used[modelName]
	t.mu.Unlock()
	if ok {
		return ts
	}
	return t.installTime(modelName)
}

// Forget drops the record of modelName.
func (t *FileTracker) Forget(modelName string) {
	if modelName == "" {
		return
	}
	t.mu.Lock()
	delete(t.used, modelName)
	t.deleted[modelName] = struct{}{}
	t.dirty = true
	t.mu.Unlock()
}

// installTime returns the modification time of the model configuration, or of
// the weights file when the model has no configuration.
func (t *FileTracker) installTime(modelName string) time.Time {
	if !filepath.IsLocal(modelName) {
		return time.Time{}
	}
	for _, name := range []string{modelName + ".yaml", modelName + ".yml", modelName} {
		if fi, err := os.Stat(filepath.Join(t.dir, name)); err == nil && !fi.IsDir() {
			return fi.ModTime()
		}
	}
	return time.Time{}
}

// Flush writes pending changes to disk. It is a no-op when nothing changed.
func (t *FileTracker) Flush() error {
	t.flushMu.Lock()
	defer t.flushMu.Unlock()

	t.mu.Lock()
	if !t.dirty {
		t.mu.Unlock()
		return nil
	}
	snapshot := make(map[string]time.Time, len(t.used))
	for k, v := range t.used {
		snapshot[k] = v
	}
	deleted := t.deleted
	t.deleted = map[string]struct{}{}
	t.dirty = false
	t.mu.Unlock()

	// Merge the file as it is now, so another process that shares the models
	// directory keeps its entries. The newest time wins.
	if onDisk, err := t.readFile(); err == nil {
		for k, v := range onDisk {
			if _, gone := deleted[k]; gone {
				continue
			}
			if cur, ok := snapshot[k]; !ok || v.After(cur) {
				snapshot[k] = v
			}
		}
	}

	if err := t.writeFile(snapshot); err != nil {
		t.mu.Lock()
		for k := range deleted {
			t.deleted[k] = struct{}{}
		}
		t.dirty = true
		t.mu.Unlock()
		return err
	}

	// Make what other processes wrote visible to LastUsed, unless the model
	// was forgotten or touched again while the file was written.
	t.mu.Lock()
	for k, v := range snapshot {
		if _, gone := t.deleted[k]; gone {
			continue
		}
		if cur, ok := t.used[k]; !ok || v.After(cur) {
			t.used[k] = v
		}
	}
	t.mu.Unlock()
	return nil
}

func (t *FileTracker) readFile() (map[string]time.Time, error) {
	data, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]time.Time{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f fileFormat
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if f.Models == nil {
		f.Models = map[string]time.Time{}
	}
	return f.Models, nil
}

// writeFile replaces the usage file atomically: it writes a temporary file in
// the same directory and renames it over the target, so a crash never leaves a
// half-written file.
func (t *FileTracker) writeFile(models map[string]time.Time) error {
	data, err := json.Marshal(fileFormat{Version: fileVersion, Models: models})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(t.dir, FileName+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, t.path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// Start runs the background flush loop until ctx ends or Close is called.
// Calling it more than once has no effect.
func (t *FileTracker) Start(ctx context.Context) {
	t.startMu.Lock()
	defer t.startMu.Unlock()
	if t.started {
		return
	}
	t.started = true
	go func() {
		defer close(t.done)
		ticker := time.NewTicker(t.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := t.Flush(); err != nil {
					xlog.Warn("Cannot write the model usage file", "path", t.path, "error", err)
				}
			case <-ctx.Done():
				return
			case <-t.stop:
				return
			}
		}
	}()
}

// Close stops the background loop and flushes once more. It is safe to call
// more than once.
func (t *FileTracker) Close() error {
	t.stopOnce.Do(func() { close(t.stop) })
	t.startMu.Lock()
	started := t.started
	t.startMu.Unlock()
	if started {
		<-t.done
	}
	return t.Flush()
}
