package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "embed"
)

// The helper is Basalt's own Python code for prompts and replies (see
// basalt_helper.py). The engine reads and writes token ids only.

//go:embed basalt_helper.py
var helperScript string

// parseEvent is one piece of classified model output.
type parseEvent struct {
	Kind string     `json:"kind"` // reasoning, content, tool_start, tool_args, tool_call
	Text string     `json:"text"`
	Call *parseCall `json:"call"`
}

type parseCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// preparedPrompt is a request rendered by the helper.
type preparedPrompt struct {
	Session  int          `json:"sid"`
	IDs      []int        `json:"ids"`
	Thinking bool         `json:"thinking"`
	MaxNew   int          `json:"max_new"`
	Keys     string       `json:"keys"`
	Events   []parseEvent `json:"events"`
}

// promptHelper is what the backend needs of the helper; tests replace it.
type promptHelper interface {
	// Start tells the helper what the running engine reported.
	Start(info map[string]string, ctxLen, slots int, grammar bool) error
	Encode(text string, special bool) ([]int, error)
	// Prompt renders an OpenAI-shaped chat request (raw: request["prompt"] is
	// a finished prompt) and opens a reply session.
	Prompt(request map[string]any, raw bool) (preparedPrompt, error)
	// Feed gives the session's generated ids. stop is true when a stop token
	// or a stop string ended the reply.
	Feed(sid int, ids []int) (evs []parseEvent, stop bool, err error)
	Finish(sid int, reason string) ([]parseEvent, error)
	Drop(sid int)
	TokenBytes(id int) ([]byte, bool)
	Close() error
}

// badRequest is an error the request caused (a bad value, a prompt that does
// not fit), as opposed to a failure of the helper.
type badRequest struct {
	msg string
	// overflow is set when the prompt does not fit the context.
	overflow *contextOverflow
}

type contextOverflow struct {
	Prompt  int `json:"prompt"`
	Context int `json:"context"`
}

func (e *badRequest) Error() string { return e.msg }

type helperProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	mu     sync.Mutex
	vocab  [][]byte
	arch   string
}

type helperReply struct {
	OK             bool             `json:"ok"`
	Error          string           `json:"error"`
	BadRequest     bool             `json:"bad_request"`
	Overflow       *contextOverflow `json:"context_overflow"`
	Arch           string           `json:"arch"`
	Vocab          []string         `json:"vocab"`
	Stop           bool             `json:"stop"`
	preparedPrompt                  // ids and events are shared with encode and feed
}

// newHelper starts `python -c <helper> <basaltRoot> <model>`. The Python needs
// Basalt's dependencies (its pyproject.toml).
func newHelper(python, basaltRoot, model string, timeout time.Duration) (*helperProc, error) {
	python, err := resolveInterpreter(python)
	if err != nil {
		return nil, fmt.Errorf("helper: python: %w", err)
	}
	if _, err := os.Stat(filepath.Join(basaltRoot, "serve", "service.py")); err != nil {
		return nil, fmt.Errorf("helper: %s is not a Basalt tree (serve/service.py is missing)", basaltRoot)
	}
	cmd := exec.Command(python, "-c", helperScript, basaltRoot, model) // #nosec G204 -- interpreter is a PATH name or an absolute file, no shell, script and paths passed as argv
	cmd.Dir = basaltRoot
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	cmd.Stderr = os.Stderr
	setChildAttrs(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start helper: %w", err)
	}
	h := &helperProc{cmd: cmd, stdin: in, stdout: bufio.NewReaderSize(out, 1<<20)}

	ch := make(chan error, 1)
	var hello helperReply
	go func() { ch <- h.read(&hello) }()
	select {
	case err := <-ch:
		if err == nil && !hello.OK {
			err = errors.New(hello.Error)
		}
		if err != nil {
			_ = h.Close()
			return nil, fmt.Errorf("helper: %w", err)
		}
	case <-time.After(timeout):
		_ = h.Close()
		return nil, fmt.Errorf("helper did not start within %s", timeout)
	}
	h.arch = hello.Arch
	h.vocab = make([][]byte, len(hello.Vocab))
	for i, s := range hello.Vocab {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			_ = h.Close()
			return nil, fmt.Errorf("helper: bad vocab entry %d: %w", i, err)
		}
		h.vocab[i] = b
	}
	return h, nil
}

func (h *helperProc) read(v any) error {
	line, err := h.stdout.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	return json.Unmarshal(line, v)
}

func (h *helperProc) call(req map[string]any, reply *helperReply) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.stdin.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("helper write: %w", err)
	}
	if err := h.read(reply); err != nil {
		return fmt.Errorf("helper: %w", err)
	}
	if !reply.OK {
		if reply.BadRequest {
			return &badRequest{msg: reply.Error, overflow: reply.Overflow}
		}
		return errors.New("helper: " + reply.Error)
	}
	return nil
}

func (h *helperProc) Start(info map[string]string, ctxLen, slots int, grammar bool) error {
	var r helperReply
	return h.call(map[string]any{"op": "start", "info": info, "context": ctxLen, "slots": slots, "grammar": grammar}, &r)
}

func (h *helperProc) Encode(text string, special bool) ([]int, error) {
	var r helperReply
	if err := h.call(map[string]any{"op": "encode", "text": text, "special": special}, &r); err != nil {
		return nil, err
	}
	return r.IDs, nil
}

func (h *helperProc) Prompt(request map[string]any, raw bool) (preparedPrompt, error) {
	var r helperReply
	if err := h.call(map[string]any{"op": "prompt", "request": request, "raw": raw}, &r); err != nil {
		return preparedPrompt{}, err
	}
	return r.preparedPrompt, nil
}

func (h *helperProc) Feed(sid int, ids []int) ([]parseEvent, bool, error) {
	var r helperReply
	if err := h.call(map[string]any{"op": "feed", "sid": sid, "ids": ids}, &r); err != nil {
		return nil, false, err
	}
	return r.Events, r.Stop, nil
}

func (h *helperProc) Finish(sid int, reason string) ([]parseEvent, error) {
	var r helperReply
	if err := h.call(map[string]any{"op": "finish", "sid": sid, "reason": reason}, &r); err != nil {
		return nil, err
	}
	return r.Events, nil
}

func (h *helperProc) Drop(sid int) {
	var r helperReply
	_ = h.call(map[string]any{"op": "drop", "sid": sid}, &r)
}

func (h *helperProc) TokenBytes(id int) ([]byte, bool) {
	if id < 0 || id >= len(h.vocab) {
		return nil, false
	}
	return h.vocab[id], true
}

func (h *helperProc) Close() error {
	if h.cmd.Process != nil {
		_ = h.stdin.Close()
		done := make(chan struct{})
		go func() { _ = h.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = h.cmd.Process.Kill()
			<-done
		}
	}
	return nil
}

// resolveInterpreter turns the python option into a program to start: a bare
// name is looked up in PATH, anything else must be an absolute executable.
func resolveInterpreter(name string) (string, error) {
	if name == "" {
		name = "python3"
	}
	if !strings.ContainsRune(name, filepath.Separator) {
		return exec.LookPath(name)
	}
	return cleanExecutable(name)
}
