package sandbox

import (
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// The timing of a Stage. They are variables so a test can shorten them.
var (
	// StageTick is how often a running stage calls its tick function.
	StageTick = 2 * time.Second
	// StageWarnAfter is how long a stage may run before it is logged as slow,
	// while it is still running, and StageWarnEvery is the time between the
	// next such lines.
	StageWarnAfter = 10 * time.Second
	StageWarnEvery = 30 * time.Second
	// OnSlowStage, when set, is called with each slow-stage warning. It is a
	// seam for tests.
	OnSlowStage func(name string, elapsed time.Duration)
)

// Stage times one step of a tool call (the wait for the sandbox, the check
// for changed files, the copy of files, a round trip to the host). It logs
// the end of the step with its duration, and it logs a warning while the step
// still runs once it is slow, so a call that hangs shows in the log before it
// ends. It also calls a tick function, which the caller uses to show progress.
type Stage struct {
	name  string
	start time.Time
	attrs []any
	stop  chan struct{}
	done  sync.WaitGroup
	once  sync.Once
}

// StartStage begins a stage. tick, when not nil, is called with the elapsed
// time every StageTick until End returns. attrs are key-value pairs for the
// log lines.
func StartStage(name string, tick func(elapsed time.Duration), attrs ...any) *Stage {
	s := &Stage{name: name, start: time.Now(), attrs: attrs, stop: make(chan struct{})}
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		t := time.NewTicker(StageTick)
		defer t.Stop()
		nextWarn := StageWarnAfter
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
			}
			el := time.Since(s.start)
			if tick != nil {
				tick(el)
			}
			if el >= nextWarn {
				nextWarn = el + StageWarnEvery
				xlog.Warn("sandbox: a stage is slow and still running", append([]any{"stage", s.name, "elapsed", el.Round(time.Second)}, s.attrs...)...)
				if OnSlowStage != nil {
					OnSlowStage(s.name, el)
				}
			}
		}
	}()
	return s
}

// End stops the stage, logs how long it took and returns the duration. more
// are key-value pairs for the log line, such as the number of files. A
// non-nil err is logged with the line. End may be called more than once.
func (s *Stage) End(err error, more ...any) time.Duration {
	took := time.Since(s.start)
	s.once.Do(func() {
		close(s.stop)
		s.done.Wait() // no tick runs after End returns
		kv := append(append([]any{"stage", s.name, "duration", took.Round(time.Millisecond)}, s.attrs...), more...)
		if err != nil {
			xlog.Warn("sandbox: a stage failed", append(kv, "error", err)...)
			return
		}
		if took >= StageWarnAfter {
			xlog.Warn("sandbox: a stage was slow", kv...)
			return
		}
		xlog.Debug("sandbox: stage done", kv...)
	})
	return took
}
