package lineengine

// Batch mode: several requests run at the same time, one per slot.
//
//	client -> engine  B<request> <slot> <max_new> ...   (SlotRequest.SlotLine)
//	                  the admission: the engine reads the prompt and answers on
//	                  the shared lines, like a request of its own
//	engine -> client  PP ..., [<logprob line>,] T <id>, DONE ...   the admission
//	engine -> client  BADM <slot> <k>    k=0: the request ended with the admission
//	                                     k=1: it goes on in its slot (its first token came)
//	                                     k=2: it goes on in its slot (no token yet)
//	engine -> client  BWAIT <slot>       no room for it now: ask again once a slot ends
//	engine -> client  ERR <message>      the admission failed
//	then, on the slot's own lines:
//	engine -> client  BP <slot> ...      a logprob line, ahead of its BT line
//	engine -> client  BT <slot> <id> [<id> ...]   one window's tokens
//	engine -> client  BDONE <slot> <produced> <finish> <ms> ...
//	client -> engine  BSTOP <slot>       end the request in the slot
//
// Admissions are one at a time: they share the request lines with each other
// and with Generate. Slot lines go to the request that owns the slot, so a
// slow consumer of one slot never holds up another slot or an admission.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/mudler/xlog"
)

// ErrNoRoom is wrapped by the error of a request the engine has no room for
// while no other request runs, so no room can come free by waiting.
var ErrNoRoom = errors.New("no room for the request")

// batchState is the routing of batch mode.
type batchState struct {
	free chan int     // the slots no request holds
	q    []*lineQueue // per slot: its BT, BP, BDONE and WAIT lines

	mu       sync.Mutex
	owned    bool          // an admission or a Generate reads the shared lines
	ended    chan struct{} // closed when a slot ends; replaced at once
	inFlight int           // slots held by a request
}

// lineQueue is an unbounded queue of lines with a wake-up channel.
type lineQueue struct {
	mu     sync.Mutex
	items  []string
	closed bool
	wake   chan struct{}
}

func newLineQueue() *lineQueue { return &lineQueue{wake: make(chan struct{}, 1)} }

func (q *lineQueue) push(l string) {
	q.mu.Lock()
	q.items = append(q.items, l)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *lineQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// pop returns the next line, or ok=false with closed=true when the queue
// ended, or ok=false with closed=false when it is empty for now.
func (q *lineQueue) pop() (l string, ok, closed bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) > 0 {
		l = q.items[0]
		q.items[0] = ""
		q.items = q.items[1:]
		return l, true, false
	}
	return "", false, q.closed
}

// drop forgets the lines left from an earlier request of the slot.
func (q *lineQueue) drop() {
	q.mu.Lock()
	q.items = nil
	q.mu.Unlock()
}

// Slots is the number of batch slots in use: the engine's count in batch mode,
// else 0.
func (e *Engine) Slots() int {
	if e.batch == nil {
		return 0
	}
	return len(e.batch.q)
}

func (e *Engine) startBatch(n int) {
	b := &batchState{free: make(chan int, n), q: make([]*lineQueue, n), ended: make(chan struct{})}
	for i := range n {
		b.free <- i
		b.q[i] = newLineQueue()
	}
	e.batch = b
	e.ctl = make(chan string, 1024)
	go e.route()
}

// slotOf reads the slot of a slot line: "<word> <slot> ...".
func slotOf(l string) (int, bool) {
	f := strings.Fields(l)
	if len(f) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(f[1])
	return n, err == nil
}

// isSlotLine tells the lines that belong to a slot.
func isSlotLine(l string) bool {
	for _, p := range []string{"BT", "BP", "BDONE", "WAIT"} {
		if isLine(l, p) {
			return true
		}
	}
	return false
}

// route sends each stdout line to its slot or to the shared lines. Shared
// lines that come while nobody reads them (diagnostics between requests) are
// dropped, so a full channel never stops the slots.
func (e *Engine) route() {
	b := e.batch
	defer func() {
		close(e.ctl)
		for _, q := range b.q {
			q.close()
		}
	}()
	for l := range e.lines {
		if isSlotLine(l) {
			if n, ok := slotOf(l); ok && n >= 0 && n < len(b.q) {
				b.q[n].push(l)
				continue
			}
			xlog.Debug(e.cfg.Name+": line for an unknown slot", "line", l)
			continue
		}
		b.mu.Lock()
		owned := b.owned
		b.mu.Unlock()
		if !owned {
			xlog.Debug(e.cfg.Name+": line outside a request", "line", l)
			continue
		}
		e.ctl <- l
	}
}

// ownControl marks the shared lines as read by a request (batch mode only).
func (e *Engine) ownControl(on bool) {
	if e.batch == nil {
		return
	}
	e.batch.mu.Lock()
	e.batch.owned = on
	e.batch.mu.Unlock()
}

// slotsBusy tells whether a request holds a slot.
func (e *Engine) slotsBusy() bool {
	if e.batch == nil {
		return false
	}
	e.batch.mu.Lock()
	defer e.batch.mu.Unlock()
	return e.batch.inFlight > 0
}

func (e *Engine) slotEnded() {
	b := e.batch
	b.mu.Lock()
	close(b.ended)
	b.ended = make(chan struct{})
	b.mu.Unlock()
}

// GenerateBatch runs one request in a batch slot, at the same time as the
// requests in the other slots. It waits for a free slot, then for its turn to
// be admitted, and calls onToken for each token, in order. Cancelling ctx, or
// an error from onToken, stops the request (STOP while it is admitted, BSTOP
// in its slot) and reads it to its end. Without batch mode it is Generate.
//
// The result has the admission's fields (prompt tokens, prompt time, resumed
// tokens, from ParseDone) and the slot's (produced, finish, decode time, from
// ParseSlotDone); Raw and Fields are the line that ended the request.
func (e *Engine) GenerateBatch(ctx context.Context, req SlotRequest, onToken func(Token) error) (Result, error) {
	if e.batch == nil {
		return e.Generate(ctx, req, onToken)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	b := e.batch
	var slot int
	select {
	case slot = <-b.free:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-e.exited:
		e.drained()
		return Result{}, fmt.Errorf("%w%s", e.died(), e.tailSuffix())
	}
	b.mu.Lock()
	b.inFlight++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.inFlight--
		b.mu.Unlock()
		b.free <- slot
	}()
	r := e.newRun(ctx, req, onToken)
	defer r.close()
	b.q[slot].drop()
	for {
		// Taken before the admission, so a slot that ends while a BWAIT is on
		// its way back still counts as the room the request waits for.
		b.mu.Lock()
		ended := b.ended
		b.mu.Unlock()
		adm, cont, wait, err := e.admit(r, req, slot)
		if err != nil {
			return Result{}, err
		}
		if wait {
			if err := e.waitRoom(ctx, slot, ended); err != nil {
				return Result{}, err
			}
			continue
		}
		if !cont {
			return adm, r.end()
		}
		res, err := e.slotPhase(r, slot)
		if err != nil {
			return Result{}, err
		}
		res.PromptTokens, res.PromptMS, res.Resumed = adm.PromptTokens, adm.PromptMS, adm.Resumed
		return res, r.end()
	}
}

// waitRoom waits until a slot ends, after a BWAIT. ended is the end channel
// taken before the admission: if a slot ended since, it returns at once.
func (e *Engine) waitRoom(ctx context.Context, slot int, ended chan struct{}) error {
	select {
	case <-ended:
		return nil
	default:
	}
	b := e.batch
	b.mu.Lock()
	others := b.inFlight > 1
	b.mu.Unlock()
	if !others {
		return &RequestError{Engine: e.cfg.Name, Err: ErrNoRoom,
			Msg: fmt.Sprintf("%v in slot %d: the engine has no room for it while no other request runs", ErrNoRoom, slot)}
	}
	select {
	case <-ended:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-e.exited:
		e.drained()
		return fmt.Errorf("%w%s", e.died(), e.tailSuffix())
	}
}

// admit runs the admission of req in slot on the shared lines. cont tells that
// the request goes on in its slot, wait that the engine has no room for it now.
func (e *Engine) admit(r *run, req SlotRequest, slot int) (res Result, cont, wait bool, err error) {
	e.reqMu.Lock()
	defer e.reqMu.Unlock()
	if !e.Alive() {
		e.drained()
		return Result{}, false, false, fmt.Errorf("%w%s", e.died(), e.tailSuffix())
	}
	e.ownControl(true)
	defer e.ownControl(false)
	for drained := false; !drained; {
		select {
		case <-e.ctl:
		default:
			drained = true
		}
	}
	r.stopCmd = "STOP"
	if r.stopped || r.ctx.Err() != nil {
		// Cancelled before its turn: it never reaches the engine.
		return Result{}, false, false, r.endUnsent()
	}
	if err := e.writeRequest(req.SlotLine(slot), req); err != nil {
		return Result{}, false, false, fmt.Errorf("write request: %w", err)
	}
	tokPrefix := e.tokenPrefix() + " "
	done := r.ctx.Done()
	var admission Result
	for {
		select {
		case <-done:
			done = nil
			r.stop()
		case <-r.resend:
			r.sendStop()
		case <-r.stopBy:
			return Result{}, false, false, e.killedAfterStop()
		case l, ok := <-e.ctl:
			if !ok {
				return Result{}, false, false, e.diedMidRequest()
			}
			switch {
			case strings.HasPrefix(l, tokPrefix):
				id, err := strconv.Atoi(strings.TrimSpace(l[len(tokPrefix):]))
				if err != nil {
					return Result{}, false, false, fmt.Errorf("malformed token line %q", l)
				}
				r.token(id)
			case e.proto.LogprobPrefix != "" && isLine(l, e.proto.LogprobPrefix):
				r.logprob(l)
			case l == "DONE" || strings.HasPrefix(l, "DONE "):
				r.flush()
				admission = e.finish(l)
			case isLine(l, "BADM"):
				f := strings.Fields(l)
				goesOn := len(f) >= 3 && (f[2] == "1" || f[2] == "2")
				if !goesOn && admission.Raw == "" {
					admission.Raw, admission.Fields = l, f
				}
				return admission, goesOn, false, nil
			case isLine(l, "BWAIT"):
				return Result{}, false, true, nil
			case strings.HasPrefix(l, "ERR"):
				msg := strings.TrimSpace(strings.TrimPrefix(l, "ERR"))
				if r.cbErr != nil {
					return Result{}, false, false, r.cbErr
				}
				return Result{}, false, false, &RequestError{Engine: e.cfg.Name, Msg: msg}
			}
		}
	}
}

// endUnsent is the error of a request that was stopped before it was sent.
func (r *run) endUnsent() error {
	if r.cbErr != nil {
		return r.cbErr
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

// slotPhase reads the request's slot lines to its BDONE.
func (e *Engine) slotPhase(r *run, slot int) (Result, error) {
	q := e.batch.q[slot]
	r.stopCmd = "BSTOP " + strconv.Itoa(slot)
	if r.stopped {
		// Stopped during the admission, which went on anyway: stop the slot.
		r.sendStop()
	}
	var lps []Token // BP lines waiting for their BT line
	done := r.ctx.Done()
	parseSlotDone := e.proto.ParseSlotDone
	if parseSlotDone == nil {
		parseSlotDone = ParseSlotDone
	}
	lpPrefix := e.proto.LogprobPrefix
	for {
		l, ok, closed := q.pop()
		if closed {
			return Result{}, e.diedMidRequest()
		}
		if !ok {
			select {
			case <-q.wake:
			case <-done:
				done = nil
				r.stop()
			case <-r.resend:
				r.sendStop()
			case <-r.stopBy:
				return Result{}, e.killedAfterStop()
			}
			continue
		}
		f := strings.Fields(l)
		switch f[0] {
		case "BP":
			if lpPrefix == "" || e.proto.ParseLogprob == nil {
				continue
			}
			var t Token
			e.proto.ParseLogprob(lpPrefix+" "+strings.Join(f[2:], " "), &t)
			lps = append(lps, t)
		case "BT":
			for k, w := range f[2:] {
				id, err := strconv.Atoi(w)
				if err != nil {
					return Result{}, fmt.Errorf("malformed slot token line %q", l)
				}
				t := Token{ID: id}
				if k < len(lps) && (!e.proto.LogprobFirst || lps[k].ID == id) {
					t = lps[k]
					t.ID = id
				}
				r.deliver(t)
			}
			lps = lps[:0]
		case "BDONE":
			res := parseSlotDone(l)
			res.Raw, res.Fields = l, f
			e.slotEnded()
			return res, nil
		}
		// WAIT: the engine waits for room; the request goes on.
	}
}
