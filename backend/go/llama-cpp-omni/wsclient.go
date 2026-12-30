package main

// The WebSocket client of the server's /backend protocol (tools/server/
// ws_handler.cpp and protocol.cpp in the fork). One connection is one
// session; the server allows one active session per process.
//
//	-> session.init {payload: {mode, use_tts, ...}}
//	<- session.created {session_id, mode}          or session.closed {reason}
//	-> input.append {input: {...}}                  any number of times
//	<- response.output.delta {kind: text|audio|listen}, response.done, ...
//	-> session.close
//	<- session.closed {reason: client_closed}, then the server closes the socket
//
// Any protocol error ends the session on the server's side with
// session.closed and a reason (fail_fast in ws_handler.cpp).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// event is one message of the server. It holds the fields of every event
// type the backend reads.
type event struct {
	Type       string          `json:"type"`
	Kind       string          `json:"kind"`
	Mode       string          `json:"mode"`
	SessionID  string          `json:"session_id"`
	ResponseID string          `json:"response_id"`
	Text       string          `json:"text"`
	Audio      *string         `json:"audio"`
	SampleRate int             `json:"sample_rate"`
	Reason     string          `json:"reason"`
	Diagnostic json.RawMessage `json:"diagnostic"`
	InputID    string          `json:"input_id"`
	UnitIndex  *int            `json:"unit_index"`
	Steps      []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	} `json:"steps"`
	ToolCallID string `json:"tool_call_id"`
	FullText   string `json:"full_text"`
	Error      string `json:"error"`
	Call       *struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"call"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Metrics struct {
		NTokens int `json:"n_tokens"`
	} `json:"metrics"`
}

// stepText is the text of the steps of an FC event.
func (e *event) stepText() string {
	var b strings.Builder
	for _, s := range e.Steps {
		if s.Kind == "text" {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

// sessionClosedError is a session the server ended, with its reason.
type sessionClosedError struct {
	Reason     string
	Diagnostic string
}

func (e *sessionClosedError) Error() string {
	msg := backendName + ": " + serverName + " closed the session: " + e.Reason
	if e.Diagnostic != "" {
		msg += " (" + e.Diagnostic + ")"
	}
	return msg
}

func closedErr(ev event) error {
	d := ""
	if len(ev.Diagnostic) > 0 && string(ev.Diagnostic) != "null" {
		d = string(ev.Diagnostic)
	}
	return &sessionClosedError{Reason: ev.Reason, Diagnostic: d}
}

// reasonSessionLimit is the server's refusal while another session is active.
const reasonSessionLimit = "session_limit_reached"

// wsSession is one open session.
type wsSession struct {
	conn    *websocket.Conn
	baseURL string
	client  *http.Client
	id      string
	mode    string

	writeMu sync.Mutex

	events  chan event
	done    chan struct{} // closed by stop
	stopped sync.Once
	readErr error // valid once events is closed
}

// openSession connects to /backend and sends session.init. A server that
// still holds the previous session (it releases the slot just after it
// closes that one) answers session_limit_reached; the open is then tried
// again until ctx ends or busyWait passes.
func openSession(ctx context.Context, baseURL string, client *http.Client, payload map[string]any, busyWait time.Duration) (*wsSession, error) {
	deadline := time.Now().Add(busyWait)
	delay := 50 * time.Millisecond
	for {
		s, err := dialOnce(ctx, baseURL, client, payload)
		var ce *sessionClosedError
		if err == nil || !errors.As(err, &ce) || ce.Reason != reasonSessionLimit || time.Now().After(deadline) {
			return s, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, 500*time.Millisecond)
	}
}

func dialOnce(ctx context.Context, baseURL string, client *http.Client, payload map[string]any) (*wsSession, error) {
	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/backend"
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second, ReadBufferSize: 64 << 10, WriteBufferSize: 64 << 10}
	conn, _, err := d.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: connect to %s: %w", backendName, serverName, err)
	}
	// Audio and images make big messages; the server has no limit of its own.
	conn.SetReadLimit(256 << 20)
	s := &wsSession{conn: conn, baseURL: baseURL, client: client, events: make(chan event, 64), done: make(chan struct{})}
	if err := s.send(map[string]any{"type": "session.init", "payload": payload}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// The init of a full-duplex session runs the system prefill before it
	// answers, and the first session also loads the model: no read deadline
	// here beyond ctx.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_, raw, err := conn.ReadMessage()
	stop()
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s: %s closed the connection before session.created: %w", backendName, serverName, err)
	}
	var ev event
	if err := json.Unmarshal(raw, &ev); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%s: %s sent invalid JSON: %w", backendName, serverName, err)
	}
	switch ev.Type {
	case "session.created":
		s.id, s.mode = ev.SessionID, ev.Mode
	case "session.closed":
		_ = conn.Close()
		return nil, closedErr(ev)
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("%s: %s answered session.init with %q", backendName, serverName, ev.Type)
	}
	go s.read()
	return s, nil
}

func (s *wsSession) read() {
	defer close(s.events)
	for {
		_, raw, err := s.conn.ReadMessage()
		if err != nil {
			s.readErr = err
			return
		}
		var ev event
		if err := json.Unmarshal(raw, &ev); err != nil {
			s.readErr = fmt.Errorf("%s: %s sent invalid JSON: %w", backendName, serverName, err)
			return
		}
		select {
		case s.events <- ev:
		case <-s.done:
			return
		}
	}
}

func (s *wsSession) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if err := s.conn.WriteMessage(websocket.TextMessage, b); err != nil {
		return fmt.Errorf("%s: send to %s: %w", backendName, serverName, err)
	}
	return nil
}

// close ends the session the way the server expects: session.close, then
// the server answers session.closed, releases the slot and closes the
// socket. Waiting for the socket to close keeps the next session from
// finding the slot taken. Events left in the queue are dropped.
func (s *wsSession) close(timeout time.Duration) {
	_ = s.send(map[string]any{"type": "session.close"})
	s.drain(timeout)
}

// abort stops a session in the middle of a response. The server reads the
// socket only between inputs, so session.close would wait for the response
// to end; POST /sessions/:id/close stops the generation and waits for the
// handler to release the session.
func (s *wsSession) abort(timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if s.id != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/sessions/"+s.id+"/close", nil)
		if err == nil {
			if resp, err := s.client.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	s.drain(time.Until(deadlineOf(ctx)))
}

func deadlineOf(ctx context.Context) time.Time {
	d, _ := ctx.Deadline()
	return d
}

// drain reads until the server closes the socket or timeout passes, then
// closes it.
func (s *wsSession) drain(timeout time.Duration) {
	t := time.NewTimer(max(timeout, 0))
	defer t.Stop()
loop:
	for {
		select {
		case _, ok := <-s.events:
			if !ok {
				break loop
			}
		case <-t.C:
			break loop
		}
	}
	s.stop()
}

// stop closes the socket and ends the reader.
func (s *wsSession) stop() {
	s.stopped.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
}
