//go:build !windows

package main

// A fake llama-omni-server for the tests. The test binary runs itself as
// the server when OMNI_FAKE_SERVER is set, so no model is needed. It speaks
// the /backend protocol as tools/server/ws_handler.cpp and protocol.cpp of
// the fork do at the pinned commit:
//
//   - one active session per process; a second session.init gets
//     session.closed {reason: session_limit_reached}, and the slot is
//     released only after the closing session.closed is sent;
//   - every protocol error ends the session with session.closed and the
//     reason the server uses (mode_mismatch, missing_audio,
//     unexpected_message_type, tool_result_error, invalid_init, ...);
//   - turn-based sessions take messages, answer with response.output.delta
//     kind=text and kind=audio (base64 float32 PCM, 24 kHz, one second per
//     delta, no sample_rate field) and end with response.done;
//   - full-duplex sessions take one input.append per unit and answer each
//     with a kind=listen delta, or text deltas and response.done; the audio
//     of a spoken unit comes later, from another goroutine, as the server's
//     Token2Wav thread sends it;
//   - FC sessions (fc_duplex) answer each unit with response.unit.started,
//     response.spoken.delta / .end, response.tool_call.begin/.delta/.done,
//     response.non_spoken.end and response.unit.committed, and take
//     input.tool_result for the next unit;
//   - POST /sessions/:id/close stops a turn in progress.
//
// The script of a turn-based reply depends on the last user text:
//
//	crash      one delta, then the process exits with status 9
//	fail       session.closed {reason: prefill_failed}
//	slow       a delta every 20 ms until the HTTP close
//	(tools)    with "<tools>" in the system text: a call of the first tool
//	           as the fork's FC markup; after a <tool_response>, plain text
//	otherwise  "echo: TEXT [images=N audios=N samples=N videos=N]"
//
// A full-duplex unit with RMS above 0.05 is speech; the first quiet unit
// after speech starts a reply of two spoken units (with tools in an FC
// session: a tool call, and the reply after the tool result).
//
// The fake appends one JSON line per event to OMNI_FAKE_LOG: "argv", every
// message received ("recv"), "http_close" and "session_end".
// OMNI_FAKE_CRASH_UNIT=N makes the process exit at the N-th duplex unit.
// OMNI_FAKE_STARTFAIL makes it exit with status 3 at start.

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var fakeLogMu sync.Mutex

func fakeLog(kind string, v any) {
	p := os.Getenv("OMNI_FAKE_LOG")
	if p == "" {
		return
	}
	fakeLogMu.Lock()
	defer fakeLogMu.Unlock()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	b, _ := json.Marshal(map[string]any{"kind": kind, "v": v, "pid": os.Getpid()})
	_, _ = f.Write(append(b, '\n'))
}

type fakeServer struct {
	mu       sync.Mutex
	active   string
	aborts   map[string]chan struct{}
	sessions int
	units    int
}

func runFakeServer() {
	if os.Getenv("OMNI_FAKE_STARTFAIL") != "" {
		fmt.Fprintln(os.Stderr, "error: failed to load model")
		os.Exit(3)
	}
	args := os.Args[1:]
	fakeLog("argv", args)
	port := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--port" {
			port = args[i+1]
		}
	}
	fs := &fakeServer{aborts: map[string]chan struct{}{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","engine":"comni"}`))
	})
	mux.HandleFunc("POST /sessions/{id}/close", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		fakeLog("http_close", id)
		fs.mu.Lock()
		ch, ok := fs.aborts[id]
		if ok && fs.active == id {
			delete(fs.aborts, id)
			close(ch)
		}
		fs.mu.Unlock()
		if !ok {
			w.WriteHeader(404)
			return
		}
		for range 2500 {
			fs.mu.Lock()
			done := fs.active != id
			fs.mu.Unlock()
			if done {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		_, _ = w.Write([]byte(`{"ok":true,"closed":true}`))
	})
	up := websocket.Upgrader{}
	mux.HandleFunc("/backend", func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		fs.handle(c)
	})
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Failed to listen:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "Omni HTTP server starting...")
	_ = http.Serve(l, mux)
}

type fakeConn struct {
	c  *websocket.Conn
	mu sync.Mutex
}

func (f *fakeConn) send(v map[string]any) {
	v["server_send_ts"] = float64(time.Now().UnixNano()) / 1e9
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.c.WriteMessage(websocket.TextMessage, b)
}

func fakeSine(n int) string {
	b := make([]byte, 4*n)
	for i := range n {
		v := float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/24000))
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func fakeRMS(b64 string) (float64, int) {
	raw, _ := base64.StdEncoding.DecodeString(b64)
	n := len(raw) / 4
	var sum float64
	for i := range n {
		f := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:])))
		sum += f * f
	}
	if n == 0 {
		return 0, 0
	}
	return math.Sqrt(sum / float64(n)), n
}

func (fs *fakeServer) handle(c *websocket.Conn) {
	conn := &fakeConn{c: c}
	defer func() { _ = c.Close() }()
	_, raw, err := c.ReadMessage()
	if err != nil {
		return
	}
	var first map[string]any
	if json.Unmarshal(raw, &first) != nil {
		conn.send(map[string]any{"type": "session.closed", "session_id": "", "reason": "invalid_json"})
		return
	}
	fakeLog("recv", first)
	p, _ := first["payload"].(map[string]any)
	if first["type"] != "session.init" || p == nil {
		conn.send(map[string]any{"type": "session.closed", "session_id": "", "reason": "invalid_init"})
		return
	}
	mode, _ := p["mode"].(string)
	if mode == "" {
		mode = "full_duplex"
	}
	if mode != "full_duplex" && mode != "turn_based" {
		conn.send(map[string]any{"type": "session.closed", "session_id": "", "reason": "invalid_init"})
		return
	}
	fc, _ := p["fc_duplex"].(bool)
	if fc {
		for _, k := range []string{"system_prompt", "instructions", "tools", "ref_audio_base64"} {
			if _, ok := p[k]; ok {
				conn.send(map[string]any{"type": "session.closed", "session_id": "", "reason": "invalid_init"})
				return
			}
		}
	}

	fs.mu.Lock()
	if fs.active != "" {
		fs.mu.Unlock()
		conn.send(map[string]any{"type": "session.closed", "session_id": "", "reason": "session_limit_reached", "diagnostic": map[string]any{"message": "server session limit reached"}})
		return
	}
	fs.sessions++
	sid := "sess_" + strconv.Itoa(fs.sessions)
	fs.active = sid
	abort := make(chan struct{})
	fs.aborts[sid] = abort
	fs.mu.Unlock()

	reason := "client_disconnected"
	defer func() {
		fakeLog("session_end", map[string]any{"id": sid, "reason": reason})
		conn.send(map[string]any{"type": "session.closed", "session_id": sid, "reason": reason})
		fs.mu.Lock()
		fs.active = ""
		delete(fs.aborts, sid)
		fs.mu.Unlock()
	}()
	if fc && mode != "full_duplex" {
		reason = "fc_requires_full_duplex"
		return
	}
	created := map[string]any{"type": "session.created", "session_id": sid, "mode": mode, "metrics": map[string]any{"backend": "llama.cpp-omni"}}
	if fc {
		created["model_family"] = "o5"
	}
	conn.send(created)

	var tools []any
	if sys, ok := p["system"].(map[string]any); ok {
		tools, _ = sys["tools"].([]any)
	}
	d := &fakeDuplex{conn: conn, sid: sid, fc: fc, tools: tools, results: map[string]string{}}
	respSeq := 0
	for {
		_, raw, err := c.ReadMessage()
		if err != nil {
			return
		}
		var msg map[string]any
		if json.Unmarshal(raw, &msg) != nil {
			reason = "invalid_json"
			return
		}
		fakeLog("recv", msg)
		typ, _ := msg["type"].(string)
		if typ == "session.close" {
			reason = "client_closed"
			return
		}
		if fc {
			typ = strings.TrimPrefix(typ, "input.")
			if typ == "append" {
				typ = "input.append"
			}
		}
		switch typ {
		case "tool_result", "standalone_event", "tool_result.delta", "tool_result.done":
			if !fc {
				reason = "unexpected_message_type"
				return
			}
			if typ == "tool_result" {
				id, _ := msg["tool_call_id"].(string)
				if _, known := d.calls[id]; !known {
					reason = "tool_result_error"
					return
				}
				content, _ := msg["content"].(string)
				d.results[id] = content
			}
			continue
		case "input.append":
		default:
			reason = "unexpected_message_type"
			return
		}
		in, _ := msg["input"].(map[string]any)
		if in == nil {
			reason = "invalid_input"
			return
		}
		respSeq++
		rid := sid + "_resp_" + strconv.Itoa(respSeq)
		_, hasMessages := in["messages"]
		if mode == "turn_based" {
			if !hasMessages {
				reason = "mode_mismatch"
				return
			}
			if r := fakeTurn(conn, sid, rid, in, abort); r != "" {
				reason = r
				return
			}
			continue
		}
		if hasMessages {
			reason = "mode_mismatch"
			return
		}
		audio, _ := in["audio_base64"].(string)
		if audio == "" {
			reason = "missing_audio"
			return
		}
		fs.mu.Lock()
		fs.units++
		units := fs.units
		fs.mu.Unlock()
		if n, _ := strconv.Atoi(os.Getenv("OMNI_FAKE_CRASH_UNIT")); n > 0 && units >= n {
			fmt.Fprintln(os.Stderr, "fake: duplex unit crashed")
			os.Exit(9)
		}
		force, _ := in["force_listen"].(bool)
		inputID, _ := in["input_id"].(string)
		d.unit(rid, audio, inputID, force)
	}
}

// fakeTurn answers one turn-based input.append; it returns a close reason
// to end the session with, or "".
func fakeTurn(conn *fakeConn, sid, rid string, in map[string]any, abort chan struct{}) string {
	msgs, _ := in["messages"].([]any)
	if len(msgs) == 0 {
		return "empty_messages"
	}
	var system, lastUser string
	images, audios, samples, videos := 0, 0, 0, 0
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		role, _ := mm["role"].(string)
		text := ""
		var parts []any
		switch c := mm["content"].(type) {
		case string:
			text = c
		case []any:
			parts = c
			for _, part := range c {
				pp, _ := part.(map[string]any)
				if pp["type"] == "text" {
					t, _ := pp["text"].(string)
					text += t
				}
			}
		}
		if role == "system" {
			system += text
		}
		if role == "user" {
			lastUser = text
			images, audios, samples, videos = 0, 0, 0, 0
			for _, part := range parts {
				pp, _ := part.(map[string]any)
				switch pp["type"] {
				case "image":
					images++
				case "audio":
					audios++
					d, _ := pp["data"].(string)
					_, n := fakeRMS(d)
					samples += n
				case "video":
					videos++
				}
			}
		}
	}
	streaming, _ := in["streaming"].(bool)
	tts, _ := in["use_tts_template"].(bool)
	delta := func(t string) {
		conn.send(map[string]any{"type": "response.output.delta", "kind": "text", "session_id": sid, "response_id": rid, "text": t})
	}
	var reply string
	switch {
	case strings.Contains(lastUser, "crash"):
		delta("partial")
		time.Sleep(50 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "fake: segmentation fault in decode")
		os.Exit(9)
	case strings.Contains(lastUser, "fail"):
		return "prefill_failed"
	case strings.Contains(lastUser, "slow"):
		for {
			select {
			case <-abort:
				return "client_closed"
			case <-time.After(20 * time.Millisecond):
				delta("tick ")
			}
		}
	case strings.Contains(system, "<tools>") && strings.Contains(lastUser, "<tool_response>"):
		reply = "It is sunny in Paris."
	case strings.Contains(system, "<tools>"):
		reply = `Let me check. <tool_call><function name="get_weather"><param name="city">Paris</param><param name="days">3</param></function></tool_call>`
	default:
		reply = fmt.Sprintf("echo: %s [images=%d audios=%d samples=%d videos=%d]", lastUser, images, audios, samples, videos)
	}
	// Small deltas, so markup arrives split as tokens do.
	for i := 0; i < len(reply); i += 5 {
		if streaming {
			delta(reply[i:min(i+5, len(reply))])
		}
	}
	var full string
	if tts {
		if streaming {
			for range 2 {
				conn.send(map[string]any{"type": "response.output.delta", "kind": "audio", "session_id": sid, "response_id": rid, "audio": fakeSine(24000)})
			}
		} else {
			full = fakeSine(48000)
		}
	}
	done := map[string]any{"type": "response.done", "session_id": sid, "response_id": rid, "text": reply, "reason": "turn_end",
		"metrics": map[string]any{"backend": "llama.cpp-omni", "n_tokens": len(strings.Fields(reply))}}
	if full != "" {
		done["audio"] = full
	} else {
		done["audio"] = nil
	}
	conn.send(done)
	return ""
}

type fakeDuplex struct {
	conn     *fakeConn
	sid      string
	fc       bool
	tools    []any
	heard    bool
	speak    int
	unitIdx  int
	calls    map[string]bool
	results  map[string]string
	answered map[string]bool
	callSeq  int
}

func (d *fakeDuplex) unit(rid, audio, inputID string, force bool) {
	rms, _ := fakeRMS(audio)
	idx := d.unitIdx
	d.unitIdx++
	if d.calls == nil {
		d.calls, d.answered = map[string]bool{}, map[string]bool{}
	}
	if d.fc {
		var toolEvents []any
		for id := range d.results {
			if !d.answered[id] {
				d.answered[id] = true
				toolEvents = append(toolEvents, map[string]any{"type": "tool_result", "tool_call_id": id})
				d.speak = 2
			}
		}
		d.conn.send(map[string]any{"type": "response.unit.started", "input_id": inputID, "unit_index": idx, "tool_events": toolEvents, "standalone_events": []any{}})
	}
	listen := func() {
		if d.fc {
			d.conn.send(map[string]any{"type": "response.spoken.end", "unit_index": idx, "reason": "listen"})
		} else {
			d.conn.send(map[string]any{"type": "response.output.delta", "kind": "listen", "session_id": d.sid, "response_id": rid, "input_id": inputID, "unit_index": idx})
		}
	}
	end := func() {
		if d.fc {
			d.conn.send(map[string]any{"type": "response.non_spoken.end", "unit_index": idx, "reason": "no_action"})
			d.conn.send(map[string]any{"type": "response.unit.committed", "unit_index": idx, "resume": map[string]any{"status": "unavailable"}})
			d.conn.send(map[string]any{"type": "response.unit.metrics", "unit_index": idx, "status": "ok"})
		}
	}
	switch {
	case force:
		d.speak = 0
		listen()
	case rms > 0.05:
		d.heard = true
		listen()
	case d.heard && d.speak == 0:
		d.heard = false
		if d.fc && len(d.tools) > 0 && len(d.results) == 0 {
			d.callSeq++
			id := "tc_" + strconv.Itoa(d.callSeq)
			d.calls[id] = true
			name := ""
			if t, ok := d.tools[0].(map[string]any); ok {
				if f, ok := t["function"].(map[string]any); ok {
					name, _ = f["name"].(string)
				}
			}
			listen()
			d.conn.send(map[string]any{"type": "response.tool_call.begin", "tool_call_id": id, "unit_index": idx})
			d.conn.send(map[string]any{"type": "response.tool_call.delta", "tool_call_id": id, "unit_index": idx, "steps": []any{map[string]any{"kind": "text", "text": `<function name="` + name + `">`}}})
			d.conn.send(map[string]any{"type": "response.tool_call.done", "tool_call_id": id, "unit_index": idx, "full_text": "", "call": map[string]any{"name": name, "arguments": map[string]any{"city": "Paris"}}})
			end()
			return
		}
		d.speak = 2
		fallthrough
	case d.speak > 0:
		text := "Hi there. "
		if d.speak == 1 {
			text = "How can I help?"
			for id, r := range d.results {
				if d.answered[id] {
					text = "Sunny: " + r
				}
			}
		}
		d.speak--
		last := d.speak == 0
		if d.fc {
			d.conn.send(map[string]any{"type": "response.spoken.delta", "unit_index": idx, "steps": []any{map[string]any{"kind": "text", "text": text}}})
			reason := "slot_eos"
			if last {
				reason = "turn_eos"
			}
			d.conn.send(map[string]any{"type": "response.spoken.end", "unit_index": idx, "reason": reason})
		} else {
			d.conn.send(map[string]any{"type": "response.output.delta", "kind": "text", "session_id": d.sid, "response_id": rid, "text": text, "input_id": inputID, "unit_index": idx})
			d.conn.send(map[string]any{"type": "response.done", "session_id": d.sid, "response_id": rid, "text": text, "reason": "turn_end", "audio": nil, "input_id": inputID, "unit_index": idx})
		}
		// Token2Wav runs behind the text.
		go func() {
			time.Sleep(30 * time.Millisecond)
			if d.fc {
				d.conn.send(map[string]any{"type": "response.spoken.delta", "unit_index": idx, "audio": fakeSine(24000), "sample_rate": 24000})
			} else {
				d.conn.send(map[string]any{"type": "response.output.delta", "kind": "audio", "session_id": d.sid, "response_id": rid, "audio": fakeSine(24000), "input_id": inputID, "unit_index": idx})
			}
		}()
	default:
		listen()
	}
	end()
}
