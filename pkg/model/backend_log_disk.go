package model

import (
	"bufio"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/mudler/LocalAI/pkg/atomicfile"
	"github.com/mudler/xlog"
)

const (
	// DefaultLogMaxSizeMB and DefaultLogRetentionDays bound the stored logs.
	DefaultLogMaxSizeMB     = 100
	DefaultLogRetentionDays = 7

	logSegmentSuffix = ".jsonl"
	runsFileName     = "runs.json"
	// maxLogSlots is how many processes can share one directory.
	maxLogSlots = 32
	// maxStoredLine cuts a line on the disk, so one line cannot fill the limit.
	maxStoredLine    = 16 << 10
	maxSegmentBytes  = 4 << 20
	minSegmentBytes  = 64 << 10
	maxSegmentAge    = 24 * time.Hour
	logSweepInterval = time.Hour
)

// LogPersistence says where and for how long the logs of the backends and the
// records of their processes are stored.
type LogPersistence struct {
	Enabled bool
	// Dir holds a numbered folder for each process that stores logs in it at
	// the same time.
	Dir           string
	MaxSizeMB     int
	RetentionDays int
}

// LogStorage is the state of the store, as the API shows it.
type LogStorage struct {
	// Persisted is false when a restart loses the logs.
	Persisted     bool  `json:"persisted"`
	MaxSizeMB     int   `json:"max_size_mb,omitempty"`
	RetentionDays int   `json:"retention_days,omitempty"`
	UsedBytes     int64 `json:"used_bytes"`
	// Error is why the last write failed. The log in memory is not affected.
	Error string `json:"error,omitempty"`
}

// logDisk stores log lines in segments: files that only grow, until they are
// full or a day old. The oldest segments go first when the limits are reached.
type logDisk struct {
	mu        sync.Mutex
	dir       string
	lock      *flock.Flock
	maxBytes  int64
	retention time.Duration
	total     int64
	open      map[string]*logSegment
	failure   string
	closed    bool
	stop      chan struct{}
}

type logSegment struct {
	path    string
	file    *os.File
	size    int64
	created time.Time
}

type storedHeader struct {
	Process string `json:"process"`
}

type storedLine struct {
	Time   time.Time `json:"t"`
	Stream string    `json:"s"`
	Run    string    `json:"r,omitempty"`
	Text   string    `json:"x"`
}

func (c LogPersistence) limits() (int64, time.Duration) {
	size, days := c.MaxSizeMB, c.RetentionDays
	if size <= 0 {
		size = DefaultLogMaxSizeMB
	}
	if days <= 0 {
		days = DefaultLogRetentionDays
	}
	return int64(size) << 20, time.Duration(days) * 24 * time.Hour
}

// openLogDisk takes the first free folder under c.Dir. Two processes never
// write to the same one: two frontends can share a data directory.
func openLogDisk(c LogPersistence) (*logDisk, error) {
	if err := privateDir(c.Dir); err != nil {
		return nil, err
	}
	for slot := range maxLogSlots {
		dir := filepath.Join(c.Dir, strconv.Itoa(slot))
		if err := privateDir(dir); err != nil {
			return nil, err
		}
		lock := flock.New(filepath.Join(dir, ".lock"), flock.SetPermissions(0o600))
		held, err := lock.TryLock()
		if err != nil {
			return nil, fmt.Errorf("locking the backend log directory: %w", err)
		}
		if !held {
			continue
		}
		d := &logDisk{dir: dir, lock: lock, open: map[string]*logSegment{}, stop: make(chan struct{})}
		d.maxBytes, d.retention = c.limits()
		d.prune(time.Now())
		go d.sweep(c.Dir)
		return d, nil
	}
	return nil, fmt.Errorf("no free folder in the backend log directory: %d processes use it", maxLogSlots)
}

// privateDir makes a directory that only the user of the server can read.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating the backend log directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- a directory needs the execute bit
		return fmt.Errorf("protecting the backend log directory: %w", err)
	}
	return nil
}

// sweep applies the age limit while nothing is written, also to the folders of
// processes that are gone.
func (d *logDisk) sweep(root string) {
	eachFreeSlot(root, d.pruneOther)
	tick := time.NewTicker(logSweepInterval)
	defer tick.Stop()
	for {
		select {
		case <-d.stop:
			return
		case now := <-tick.C:
			d.mu.Lock()
			d.prune(now)
			d.mu.Unlock()
			eachFreeSlot(root, d.pruneOther)
		}
	}
}

// eachFreeSlot calls f with each folder that no running process uses.
func eachFreeSlot(root string, f func(dir string)) {
	for slot := range maxLogSlots {
		dir := filepath.Join(root, strconv.Itoa(slot))
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		lock := flock.New(filepath.Join(dir, ".lock"), flock.SetPermissions(0o600))
		if held, err := lock.TryLock(); err != nil || !held {
			continue
		}
		f(dir)
		_ = lock.Unlock()
	}
}

func (d *logDisk) pruneOther(dir string) {
	other := logDisk{dir: dir, maxBytes: d.maxBytes, retention: d.retention, open: map[string]*logSegment{}}
	other.prune(time.Now())
	if runs, err := os.Stat(filepath.Join(dir, runsFileName)); err == nil && time.Since(runs.ModTime()) > d.retention {
		_ = os.Remove(filepath.Join(dir, runsFileName))
	}
}

// deleteStoredLogs removes what earlier processes stored under root.
func deleteStoredLogs(root string) {
	if root == "" {
		return
	}
	eachFreeSlot(root, func(dir string) {
		for _, s := range listSegments(dir) {
			_ = os.Remove(s.path)
		}
		_ = os.Remove(filepath.Join(dir, runsFileName))
	})
}

type segmentFile struct {
	path     string
	process  string // hash of the process key
	name     string
	size     int64
	modified time.Time
}

func processHash(process string) string {
	sum := sha256.Sum256([]byte(process))
	return hex.EncodeToString(sum[:8])
}

// listSegments returns the segments, the oldest first.
func listSegments(dir string) []segmentFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []segmentFile
	for _, e := range entries {
		hash, _, ok := strings.Cut(e.Name(), "-")
		if !ok || !strings.HasSuffix(e.Name(), logSegmentSuffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, segmentFile{path: filepath.Join(dir, e.Name()), process: hash, name: e.Name(), size: info.Size(), modified: info.ModTime()})
	}
	slices.SortFunc(out, func(a, b segmentFile) int {
		return cmp.Or(a.modified.Compare(b.modified), strings.Compare(a.name, b.name))
	})
	return out
}

// prune removes segments past the age limit, and then the oldest ones until
// the size is well under its limit, so that not every line prunes again.
func (d *logDisk) prune(now time.Time) {
	segments := listSegments(d.dir)
	d.total = 0
	for _, s := range segments {
		d.total += s.size
	}
	over := d.total > d.maxBytes
	for _, s := range segments {
		old := now.Sub(s.modified) > d.retention
		if !old && (!over || d.total <= d.maxBytes/10*9) {
			continue
		}
		for process, seg := range d.open {
			if seg.path == s.path {
				_ = seg.file.Close()
				delete(d.open, process)
			}
		}
		if err := os.Remove(s.path); err != nil {
			xlog.Warn("Could not remove an old backend log", "error", err)
			continue
		}
		d.total -= s.size
	}
}

func (d *logDisk) segmentLimit() int64 {
	return min(max(d.maxBytes/8, minSegmentBytes), maxSegmentBytes)
}

func (d *logDisk) append(process string, line BackendLogLine) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if err := d.write(process, line); err != nil {
		if d.failure == "" {
			xlog.Warn("Could not store a line of a backend log; the log in memory goes on", "error", err)
		}
		d.failure = err.Error()
		return
	}
	d.failure = ""
}

func (d *logDisk) write(process string, line BackendLogLine) error {
	seg := d.open[process]
	if seg != nil && (seg.size >= d.segmentLimit() || line.Timestamp.Sub(seg.created) > maxSegmentAge) {
		_ = seg.file.Close()
		delete(d.open, process)
		seg = nil
	}
	if seg == nil {
		path := filepath.Join(d.dir, fmt.Sprintf("%s-%020d%s", processHash(process), line.Timestamp.UnixNano(), logSegmentSuffix))
		// #nosec G304 -- the name is a hash and a number under our own directory.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		seg = &logSegment{path: path, file: f, created: line.Timestamp}
		d.open[process] = seg
		if err := d.writeRecord(seg, storedHeader{Process: process}); err != nil {
			return err
		}
	}
	text := line.Text
	if len(text) > maxStoredLine {
		text = strings.ToValidUTF8(text[:maxStoredLine], "") + "…"
	}
	if err := d.writeRecord(seg, storedLine{Time: line.Timestamp, Stream: line.Stream, Run: line.Run, Text: text}); err != nil {
		return err
	}
	if d.total > d.maxBytes {
		d.prune(line.Timestamp)
	}
	return nil
}

func (d *logDisk) writeRecord(seg *logSegment, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	n, err := seg.file.Write(append(data, '\n'))
	seg.size += int64(n)
	d.total += int64(n)
	return err
}

// writeRuns stores the process records. They change only when a process starts
// or ends, so the whole file is written each time.
func (d *logDisk) writeRuns(runs []BackendRun) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if err := atomicfile.WriteJSON(filepath.Join(d.dir, runsFileName), runs, 0o600); err != nil {
		xlog.Warn("Could not store the records of the backend processes", "error", err)
		d.failure = err.Error()
	}
}

// readRuns returns the records of the previous process that used the folder.
// Nobody saw the end of a process that still ran then.
func (d *logDisk) readRuns() []BackendRun {
	data, err := os.ReadFile(filepath.Join(d.dir, runsFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var runs []BackendRun
	if err == nil {
		err = json.Unmarshal(data, &runs)
	}
	if err != nil {
		xlog.Warn("Could not read the stored records of the backend processes", "error", err)
		return nil
	}
	cutoff := time.Now().Add(-d.retention)
	runs = slices.DeleteFunc(runs, func(r BackendRun) bool {
		return r.StartedAt.Before(cutoff) && (r.EndedAt == nil || r.EndedAt.Before(cutoff))
	})
	for i := range runs {
		runs[i].Earlier = true
		if runs[i].Status == RunRunning {
			runs[i].Status = RunUnknown
		}
	}
	return runs
}

// readLines returns the last lines of the processes that match accepts, by
// process key. run narrows them to one process.
func (d *logDisk) readLines(match func(process string) bool, run string, limit int) map[string][]BackendLogLine {
	d.mu.Lock()
	segments := listSegments(d.dir)
	cutoff := time.Now().Add(-d.retention)
	d.mu.Unlock()
	// By name, so the segments of one process are in the order of their time.
	slices.SortFunc(segments, func(a, b segmentFile) int { return strings.Compare(a.name, b.name) })

	out := map[string][]BackendLogLine{}
	skip := map[string]bool{}
	for _, s := range slices.Backward(segments) {
		if skip[s.process] {
			continue
		}
		process, lines := readSegment(s.path, run, cutoff, match)
		if process == "" {
			continue
		}
		if !match(process) {
			skip[s.process] = true
			continue
		}
		all := append(lines, out[process]...)
		if len(all) >= limit {
			all = slices.Clone(all[len(all)-limit:])
			skip[s.process] = true
		}
		if len(all) > 0 {
			out[process] = all
		}
	}
	return out
}

func readSegment(path, run string, cutoff time.Time, match func(string) bool) (process string, lines []BackendLogLine) {
	// #nosec G304 -- a file of our own directory.
	f, err := os.Open(path)
	if err != nil {
		return "", nil
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	first, err := r.ReadBytes('\n')
	var header storedHeader
	if err != nil || json.Unmarshal(first, &header) != nil || header.Process == "" {
		return "", nil
	}
	if !match(header.Process) {
		return header.Process, nil
	}
	for {
		data, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) || err != nil {
			// Without its end a line was cut by a crash of the machine.
			return header.Process, lines
		}
		var l storedLine
		if json.Unmarshal(data, &l) != nil || l.Time.Before(cutoff) || run != "" && l.Run != run {
			continue
		}
		lines = append(lines, BackendLogLine{Timestamp: l.Time, Stream: l.Stream, Text: l.Text, Run: l.Run})
	}
}

// clear removes the stored lines of the processes that match accepts.
func (d *logDisk) clear(match func(process string) bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for process, seg := range d.open {
		if match(process) {
			_ = seg.file.Close()
			delete(d.open, process)
		}
	}
	for _, s := range listSegments(d.dir) {
		process, _ := readSegment(s.path, "-", time.Time{}, func(string) bool { return false })
		if match(process) && os.Remove(s.path) == nil {
			d.total -= s.size
		}
	}
}

func (d *logDisk) storage() LogStorage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return LogStorage{
		Persisted: true, MaxSizeMB: int(d.maxBytes >> 20), RetentionDays: int(d.retention / (24 * time.Hour)),
		UsedBytes: d.total, Error: d.failure,
	}
}

func (d *logDisk) setLimits(c LogPersistence) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.maxBytes, d.retention = c.limits()
	d.prune(time.Now())
}

func (d *logDisk) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.closed = true
	close(d.stop)
	for _, seg := range maps.All(d.open) {
		_ = seg.file.Close()
	}
	d.open = nil
	_ = d.lock.Unlock()
}

// SetPersistence stores the logs and the process records under c.Dir, changes
// the limits of the store, or ends it. Ending it deletes what was stored: an
// administrator who turns it off wants no copy on the disk.
func (s *BackendLogStore) SetPersistence(c LogPersistence) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	disk := s.disk.Load()
	if !c.Enabled || c.Dir == "" {
		s.disk.Store(nil)
		if disk != nil {
			disk.close()
		}
		deleteStoredLogs(c.Dir)
		return nil
	}
	if disk != nil {
		disk.setLimits(c)
		return nil
	}
	disk, err := openLogDisk(c)
	if err != nil {
		return err
	}
	s.restore(disk)
	return nil
}

// restore takes over what the previous process stored, and stores from now on.
func (s *BackendLogStore) restore(disk *logDisk) {
	for process, lines := range disk.readLines(func(string) bool { return true }, "", s.maxLines) {
		buf := s.getOrCreateBuffer(process)
		buf.mu.Lock()
		if buf.queue.Empty() {
			for _, l := range lines {
				buf.queue.Enqueue(l)
			}
		}
		buf.mu.Unlock()
	}
	s.runsMu.Lock()
	s.runs = boundRuns(append(disk.readRuns(), s.runs...))
	disk.writeRuns(s.runs)
	s.disk.Store(disk)
	s.runsMu.Unlock()
}

// Storage says whether and how the logs are stored.
func (s *BackendLogStore) Storage() LogStorage {
	if disk := s.disk.Load(); disk != nil {
		return disk.storage()
	}
	return LogStorage{}
}

// Close waits a moment for the records of the processes that were just stopped,
// then ends the store and keeps its files.
func (s *BackendLogStore) Close() {
	s.waitRunsEnded(2 * time.Second)
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	if disk := s.disk.Swap(nil); disk != nil {
		disk.close()
	}
}
