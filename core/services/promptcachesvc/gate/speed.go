package gate

import (
	"sync"
	"time"
)

// smoothing is the weight of a new transfer in the average: high enough to
// follow a link that changes, low enough that one transfer does not decide.
const smoothing = 0.3

// LinkSpeed is the moving average of the speed of the link to the store. The
// first transfer, a probe, seeds it. It is safe for concurrent use.
type LinkSpeed struct {
	mu  sync.Mutex
	bps float64
}

// Observe records a transfer of bytes that took d.
func (l *LinkSpeed) Observe(bytes int64, d time.Duration) {
	if bytes <= 0 || d <= 0 {
		return
	}
	bps := float64(bytes) / d.Seconds()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.bps == 0 {
		l.bps = bps
		return
	}
	l.bps += smoothing * (bps - l.bps)
}

// Bps is the speed in bytes per second, 0 before the first transfer.
func (l *LinkSpeed) Bps() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bps
}
