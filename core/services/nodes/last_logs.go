package nodes

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/model"
)

const (
	maxLastLogs      = 50
	maxLastLogLines  = 500
	maxLastLogBytes  = 512 << 10
	lastLogRetention = 24 * time.Hour
)

// LastLogs keeps the end of the worker logs that this frontend relayed to a
// viewer. When the worker is gone, they are all that the frontend can offer: it
// does not copy a log that nobody opened.
//
// Distributed state: documented per-instance. The lines are in the memory of the
// frontend that relayed them, never on its disk or in the database.
type LastLogs struct {
	mu   sync.Mutex
	logs map[lastLogKey]*lastLog
}

type lastLogKey struct{ nodeID, modelID string }

type lastLog struct {
	lines  []model.BackendLogLine
	bytes  int
	readAt time.Time
}

// LastLog is the end of a log, as the frontend last read it from the worker.
type LastLog struct {
	Lines []model.BackendLogLine `json:"lines"`
	// ReadAt is when the frontend last got lines from the worker. What the
	// backend printed after it is not here.
	ReadAt time.Time `json:"read_at"`
}

// Replace keeps lines as the whole log that the worker just sent.
func (l *LastLogs) Replace(nodeID, modelID string, lines []model.BackendLogLine) {
	l.change(nodeID, modelID, func(log *lastLog) { log.lines, log.bytes = nil, 0; log.add(lines...) })
}

// Append adds a line that the worker streamed.
func (l *LastLogs) Append(nodeID, modelID string, line model.BackendLogLine) {
	l.change(nodeID, modelID, func(log *lastLog) { log.add(line) })
}

func (l *LastLogs) change(nodeID, modelID string, change func(*lastLog)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logs == nil {
		l.logs = map[lastLogKey]*lastLog{}
	}
	key := lastLogKey{nodeID, modelID}
	log := l.logs[key]
	if log == nil {
		log = &lastLog{}
		l.logs[key] = log
	}
	change(log)
	log.readAt = time.Now()
	l.prune()
}

func (log *lastLog) add(lines ...model.BackendLogLine) {
	for _, line := range lines {
		if len(line.Text) > maxLastLogBytes/8 {
			line.Text = strings.ToValidUTF8(line.Text[:maxLastLogBytes/8], "") + "…"
		}
		log.lines = append(log.lines, line)
		log.bytes += len(line.Text)
	}
	drop := 0
	for len(log.lines)-drop > maxLastLogLines || log.bytes > maxLastLogBytes {
		log.bytes -= len(log.lines[drop].Text)
		drop++
	}
	log.lines = log.lines[drop:]
}

func (l *LastLogs) prune() {
	for len(l.logs) > 0 {
		var oldest lastLogKey
		var at time.Time
		for key, log := range l.logs {
			if at.IsZero() || log.readAt.Before(at) {
				oldest, at = key, log.readAt
			}
		}
		if len(l.logs) <= maxLastLogs && time.Since(at) < lastLogRetention {
			return
		}
		delete(l.logs, oldest)
	}
}

// Get returns the last known log of a model on a worker.
func (l *LastLogs) Get(nodeID, modelID string) (LastLog, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune()
	log, ok := l.logs[lastLogKey{nodeID, modelID}]
	if !ok || len(log.lines) == 0 {
		return LastLog{}, false
	}
	return LastLog{Lines: slices.Clone(log.lines), ReadAt: log.readAt}, true
}

// Models returns the models of a worker that have a last known log, with the
// time of the last read.
func (l *LastLogs) Models(nodeID string) map[string]time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune()
	var out map[string]time.Time
	for key, log := range l.logs {
		if key.nodeID == nodeID && len(log.lines) > 0 {
			if out == nil {
				out = map[string]time.Time{}
			}
			out[key.modelID] = log.readAt
		}
	}
	return out
}

// Forget drops the logs of a removed worker.
func (l *LastLogs) Forget(nodeID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key := range l.logs {
		if key.nodeID == nodeID {
			delete(l.logs, key)
		}
	}
}
