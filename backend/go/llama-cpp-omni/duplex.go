package main

// AudioToAudioStream: a realtime session on the server's full-duplex mode.
//
// The model listens all the time. The backend cuts the input into the
// 1-second units the server expects and sends one unit at a time, the next
// only once the server has finished the previous one (a listen delta or a
// response.done per unit; response.unit.committed in an FC session). For
// each unit the model decides itself whether to listen or to speak.
//
// LocalAI's realtime contract wants the backend to report the user's turn
// (speech_started, speech_stopped, committed) and to speak only after
// response.create. The mapping:
//
//   - speech_started: the first input windows above vad_threshold while no
//     user turn is open. It also lets the endpoint cancel a reply in flight
//     (barge-in).
//   - speech_stopped + committed: the model starts to speak. That is the
//     model's own end-of-turn decision. Its output from then on is held
//     until response.create comes, and goes out after it.
//   - response.done: the model goes back to listening (or ends its turn),
//     after a short wait for the speech audio, which the server synthesizes
//     behind the text.
//   - response.create with no output held: the backend feeds the model
//     silent units until it speaks (at most max_pad_units). The same padding
//     keeps a reply going when the client sends no more audio.
//   - response.cancel: the reply ends at once with status cancelled; the
//     next units go out with force_listen, and the model's output is dropped,
//     until the model listens again.
//
// With tools, the session is an FC session (fc_duplex), the only session
// kind in which the fork renders tools and reports calls. A call becomes
// response.function_call_arguments.done with the server's tool_call_id; the
// function_call_output the client sends back goes to the server as
// input.tool_result, which the model reads with the next unit.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/xlog"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/sidecar"
)

const (
	unitBytes   = inputRate * 2 // one second of 16-bit mono at 16 kHz
	vadWindow   = inputRate / 50 * 2
	vadWindows  = 3 // consecutive voiced windows that start a turn
	drainIdle   = 800 * time.Millisecond
	drainMax    = 5 * time.Second
	padIdle     = 300 * time.Millisecond
	maxBacklog  = 10 * unitBytes
	maxReplyPad = 120 // silent units that keep one reply going
	tickEvery   = 50 * time.Millisecond
)

type respPhase int

const (
	phaseIdle    respPhase = iota
	phasePending           // the model speaks; its output waits for response.create
	phaseActive            // response.create came; output goes out
)

type duplex struct {
	b   *Omni
	out chan<- *pb.AudioToAudioResponse
	seq int64

	sc  *sidecar.Process
	cfg loadConfig
	s   *wsSession

	// session settings
	inRate, outRate int
	detect          bool
	fc              bool
	wantAudio       bool
	system          string
	toolsJSON       string

	// input
	inBuf      []byte
	lastInput  time.Time
	voiced     int
	inputMs    int64
	units      int
	inFlight   bool
	unitCommit map[int]bool // FC units already counted as done

	// turns
	userTurn bool
	itemSeq  int
	itemID   string

	// the model and the response
	speaking       bool
	phase          respPhase
	held           []*pb.AudioToAudioResponse
	text           strings.Builder
	toolCalls      int
	turnDone       bool
	turnDoneAt     time.Time
	lastAudioAt    time.Time
	padded         int
	suppress       bool
	expectFollowup bool
	lastRespEnd    time.Time
}

func (b *Omni) AudioToAudioStream(in <-chan *pb.AudioToAudioRequest, out chan<- *pb.AudioToAudioResponse) error {
	defer close(out)
	d := &duplex{b: b, out: out, unitCommit: map[int]bool{}}
	err := d.run(in)
	if err != nil {
		xlog.Warn(backendName+": realtime stream ended", "error", err)
	}
	return err
}

func (d *duplex) emit(ev string, meta any, pcm []byte) {
	d.seq++
	r := &pb.AudioToAudioResponse{Event: ev, Sequence: d.seq}
	if meta != nil {
		r.Meta = metaJSON(meta)
	}
	if pcm != nil {
		r.Pcm = pcm
		r.SampleRate = int32(d.outRate)
	}
	d.out <- r
}

func (d *duplex) fail(typ, msg string, scoped bool) {
	d.emit("error", map[string]any{"type": typ, "message": msg, "response_scoped": scoped}, nil)
}

func (d *duplex) run(in <-chan *pb.AudioToAudioRequest) error {
	first, ok := <-in
	if !ok {
		return nil
	}
	cfgMsg := first.GetConfig()
	if cfgMsg == nil {
		d.fail("invalid_request_error", "the first message of the stream must be its config", true)
		return errors.New(backendName + ": the stream did not start with a config")
	}
	if err := d.configure(cfgMsg); err != nil {
		d.fail("invalid_request_error", err.Error(), true)
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), duplexQueueWait)
	release, err := d.b.slot.acquire(ctx, true)
	cancel()
	if err != nil {
		d.fail("server_error", err.Error(), true)
		return err
	}
	defer release()

	sc, cfg, err := d.b.ready(context.Background())
	if err != nil {
		d.fail("server_error", err.Error(), true)
		return err
	}
	d.sc, d.cfg = sc, cfg
	if d.wantAudio && !cfg.useTTS {
		d.wantAudio = false
		xlog.Warn(backendName + ": the model is loaded with use_tts:false; the realtime session answers in text")
	}
	if err := d.open(); err != nil {
		d.fail("server_error", err.Error(), true)
		return err
	}
	defer func() {
		if d.s != nil {
			d.s.close(30 * time.Second)
		}
	}()
	d.emit("session.created", d.sessionMeta(), nil)

	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	for {
		select {
		case req, ok := <-in:
			if !ok {
				return nil
			}
			if err := d.request(req); err != nil {
				return err
			}
		case ev, ok := <-d.s.events:
			if !ok {
				err := d.b.streamErr(d.sc, d.s)
				d.fail("server_error", err.Error(), d.phase == phaseActive)
				d.s = nil
				return err
			}
			if err := d.serverEvent(ev); err != nil {
				return err
			}
		case <-tick.C:
		}
		if err := d.step(); err != nil {
			return err
		}
	}
}

func (d *duplex) configure(c *pb.AudioToAudioConfig) error {
	in, out := int(c.GetInputSampleRate()), int(c.GetOutputSampleRate())
	if in <= 0 {
		in = inputRate
	}
	if out <= 0 {
		out = outputRate
	}
	// Checked before anything is set, so a refused update keeps the session
	// as it was.
	if !validSampleRate(in) || !validSampleRate(out) {
		return fmt.Errorf("sample rates %d Hz in and %d Hz out: each must be %d to %d Hz",
			in, out, minSampleRate, maxSampleRate)
	}
	d.inRate, d.outRate = in, out
	d.system = c.GetSystemPrompt()
	d.wantAudio = true
	params := c.GetParams()
	if mods := params["output_modalities"]; mods != "" {
		var list []string
		if err := json.Unmarshal([]byte(mods), &list); err == nil {
			d.wantAudio = false
			for _, m := range list {
				if m == "audio" {
					d.wantAudio = true
				}
			}
		}
	}
	d.detect = params["turn_detection"] == "server_vad"
	tools, err := parseTools(c.GetTools())
	if err != nil {
		return err
	}
	if len(tools) > 0 && params["tool_choice"] != "none" {
		d.toolsJSON = c.GetTools()
		d.fc = true
	} else {
		d.toolsJSON, d.fc = "", false
	}
	if v := c.GetVoice(); v != "" {
		xlog.Debug(backendName+": the model has no voice table; ignoring the voice", "voice", v)
	}
	return nil
}

func (d *duplex) sessionMeta() map[string]any {
	return map[string]any{
		"input_sample_rate":  d.inRate,
		"output_sample_rate": d.outRate,
		"voices":             []string{},
		"turn_detection":     d.detect,
	}
}

// open starts the server session for the current settings.
func (d *duplex) open() error {
	init := map[string]any{"mode": "full_duplex", "use_tts": d.cfg.useTTS}
	if d.fc {
		var tools json.RawMessage = []byte(d.toolsJSON)
		sys := map[string]any{"tools": tools}
		if d.system != "" {
			sys["segments"] = []any{map[string]any{"kind": "text", "text": d.system}}
		}
		init["fc_duplex"] = true
		init["input_mode"] = "audio"
		init["system"] = sys
		init["generate_audio"] = d.wantAudio && d.cfg.useTTS
	} else if d.system != "" {
		init["system_prompt"] = d.system
	}
	ctx, cancel := context.WithTimeout(context.Background(), d.cfg.warmupTimeout)
	defer cancel()
	s, err := openSession(ctx, d.sc.BaseURL(), d.b.client, init, sessionBusyWait)
	if err != nil {
		return d.b.withExit(d.sc, err)
	}
	d.s = s
	return nil
}

// request handles one message from LocalAI.
func (d *duplex) request(req *pb.AudioToAudioRequest) error {
	switch p := req.GetPayload().(type) {
	case *pb.AudioToAudioRequest_Config:
		// A later config is a reset: only settings that need no new session.
		if err := d.configure(p.Config); err != nil {
			d.fail("invalid_request_error", err.Error(), false)
		}
		d.emit("session.updated", d.sessionMeta(), nil)
	case *pb.AudioToAudioRequest_Frame:
		d.frame(p.Frame.GetPcm())
		if p.Frame.GetEndOfInput() && !d.detect {
			return d.commit()
		}
	case *pb.AudioToAudioRequest_Control:
		return d.control(p.Control.GetEvent(), p.Control.GetPayload())
	}
	return nil
}

func (d *duplex) frame(pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	pcm = resamplePCM16(pcm, d.inRate, inputRate)
	d.lastInput = time.Now()
	start := d.inputMs
	d.inputMs += int64(len(pcm) / 2 * 1000 / inputRate)
	if d.detect && !d.userTurn {
		for off := 0; off+vadWindow <= len(pcm); off += vadWindow {
			if rms16(pcm[off:off+vadWindow]) >= d.cfg.vadThreshold {
				d.voiced++
			} else {
				d.voiced = 0
			}
			if d.voiced >= vadWindows {
				d.startUserTurn(start + int64(off/2*1000/inputRate))
				break
			}
		}
	}
	d.inBuf = append(d.inBuf, pcm...)
	if len(d.inBuf) > maxBacklog {
		// The model runs slower than real time: drop the oldest audio
		// rather than let the latency grow without end.
		d.inBuf = d.inBuf[len(d.inBuf)-maxBacklog:]
	}
}

func (d *duplex) startUserTurn(atMs int64) {
	d.userTurn = true
	d.expectFollowup = false
	d.voiced = 0
	d.itemSeq++
	d.itemID = "omni_item_" + strconv.Itoa(d.itemSeq)
	d.emit("input_audio_buffer.speech_started", map[string]any{"item_id": d.itemID, "audio_start_ms": atMs}, nil)
}

func (d *duplex) control(name string, payload []byte) error {
	switch name {
	case "input_audio_buffer.commit":
		return d.commit()
	case "input_audio_buffer.clear":
		d.inBuf = nil
	case "response.create":
		d.responseCreate()
	case "response.cancel":
		d.cancel()
	case "conversation.item.create":
		return d.itemCreate(payload)
	case "session.update":
		return d.sessionUpdate(payload)
	default:
		xlog.Debug(backendName+": ignoring control event", "event", name)
	}
	return nil
}

// commit closes a user turn of manual mode: the partial unit is padded and
// sent, so the model hears all of it.
func (d *duplex) commit() error {
	if d.itemID == "" || !d.userTurn {
		d.itemSeq++
		d.itemID = "omni_item_" + strconv.Itoa(d.itemSeq)
	}
	d.userTurn = false
	d.emit("input_audio_buffer.committed", map[string]any{"item_id": d.itemID}, nil)
	if n := len(d.inBuf) % unitBytes; n != 0 {
		d.inBuf = append(d.inBuf, make([]byte, unitBytes-n)...)
	}
	return nil
}

func (d *duplex) responseCreate() {
	switch d.phase {
	case phaseActive:
		d.fail("conversation_already_has_active_response", "a response is already in progress", false)
	case phasePending:
		d.phase = phaseActive
		for _, r := range d.held {
			d.seq++
			r.Sequence = d.seq
			d.out <- r
		}
		d.held = nil
	default:
		d.phase = phaseActive
		d.padded = 0
		d.text.Reset()
		d.toolCalls = 0
	}
	d.expectFollowup = false
}

func (d *duplex) cancel() {
	if d.phase == phaseIdle {
		d.fail("response_cancel_not_active", "no response is in progress", false)
		return
	}
	if d.phase == phaseActive {
		d.emit("response.done", map[string]any{"status": "cancelled", "text": d.text.String()}, nil)
	}
	if d.speaking {
		d.suppress = true
	}
	d.endResponse()
}

func (d *duplex) itemCreate(payload []byte) error {
	var item struct {
		Type    string `json:"type"`
		CallID  string `json:"call_id"`
		Output  string `json:"output"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(payload, &item); err != nil {
		d.fail("invalid_request_error", "conversation.item.create: "+err.Error(), false)
		return nil
	}
	switch item.Type {
	case "function_call_output":
		if !d.fc {
			d.fail("invalid_request_error", "a tool result needs a session that declared tools", false)
			return nil
		}
		d.expectFollowup = true
		return d.s.send(map[string]any{"type": "input.tool_result", "tool_call_id": item.CallID, "content": item.Output})
	case "message":
		var text strings.Builder
		for _, c := range item.Content {
			text.WriteString(c.Text)
		}
		if !d.fc || text.Len() == 0 {
			d.fail("invalid_request_error", "this model takes text in a realtime session only as an event of a session with tools", false)
			return nil
		}
		// The FC protocol's way to put text in front of the model: a
		// standalone event, read with the next unit.
		return d.s.send(map[string]any{"type": "input.standalone_event", "content": text.String(), "event_id": "item_" + strconv.Itoa(d.units)})
	}
	d.fail("invalid_request_error", "unsupported conversation item "+item.Type, false)
	return nil
}

func (d *duplex) sessionUpdate(payload []byte) error {
	var u struct {
		TurnDetection *string         `json:"turn_detection"`
		Instructions  *string         `json:"instructions"`
		Tools         json.RawMessage `json:"tools"`
		Modalities    []string        `json:"output_modalities"`
	}
	if err := json.Unmarshal(payload, &u); err != nil {
		d.fail("invalid_request_error", "session.update: "+err.Error(), false)
		return nil
	}
	if u.TurnDetection != nil {
		d.detect = *u.TurnDetection == "server_vad"
	}
	if u.Modalities != nil {
		d.wantAudio = false
		for _, m := range u.Modalities {
			if m == "audio" {
				d.wantAudio = true
			}
		}
	}
	reopen := false
	if u.Instructions != nil && *u.Instructions != d.system {
		d.system, reopen = *u.Instructions, true
	}
	if len(u.Tools) > 0 {
		tools, err := parseTools(string(u.Tools))
		if err != nil {
			d.fail("invalid_request_error", err.Error(), false)
			return nil
		}
		if len(tools) > 0 {
			d.toolsJSON, d.fc = string(u.Tools), true
		} else {
			d.toolsJSON, d.fc = "", false
		}
		reopen = true
	}
	if reopen {
		// The server takes the system prompt and the tools at session.init
		// only. Before the first unit the session can start again; after,
		// the model has already heard the user under the old settings.
		if d.units > 0 {
			d.fail("invalid_request_error", "instructions and tools cannot change after the session has started", false)
		} else {
			d.s.close(30 * time.Second)
			d.s = nil
			if err := d.open(); err != nil {
				d.fail("server_error", err.Error(), true)
				return err
			}
		}
	}
	d.emit("session.updated", d.sessionMeta(), nil)
	return nil
}

// serverEvent handles one event of the server.
func (d *duplex) serverEvent(ev event) error {
	switch ev.Type {
	// The plain full-duplex dialect.
	case "response.output.delta":
		switch ev.Kind {
		case "text":
			d.modelText(ev.Text)
		case "audio":
			if ev.Audio != nil {
				d.modelAudio(*ev.Audio, ev.SampleRate)
			}
		case "listen":
			d.modelListens()
			d.unitDone(-1)
		}
	case "response.done":
		d.unitDone(-1)

	// The FC dialect.
	case "response.spoken.delta":
		if ev.Audio != nil && *ev.Audio != "" {
			d.modelAudio(*ev.Audio, ev.SampleRate)
		} else if t := ev.stepText(); t != "" {
			d.modelText(t)
		}
	case "response.spoken.end":
		switch ev.Reason {
		case "listen":
			d.modelListens()
		case "turn_eos":
			d.modelTurnEnds()
		}
	case "response.tool_call.done":
		d.toolCall(ev)
	case "response.unit.committed":
		idx := -1
		if ev.UnitIndex != nil {
			idx = *ev.UnitIndex
		}
		d.unitDone(idx)
	case "response.warning":
		xlog.Warn(backendName+": "+serverName+" warning", "code", ev.Code, "message", ev.Message)

	case "session.closed":
		err := closedErr(ev)
		d.fail("server_error", err.Error(), d.phase == phaseActive)
		d.s.stop()
		d.s = nil
		return d.b.withExit(d.sc, err)
	}
	return nil
}

func (d *duplex) unitDone(idx int) {
	if idx >= 0 {
		if d.unitCommit[idx] {
			return
		}
		d.unitCommit[idx] = true
	}
	d.inFlight = false
}

// modelSpeaks is the model's first output of a reply.
func (d *duplex) modelSpeaks() {
	if d.speaking {
		return
	}
	d.speaking = true
	d.turnDone = false
	switch d.phase {
	case phaseActive, phasePending:
		// The reply that response.create asked for, or more of the one held.
	default:
		d.phase = phasePending
		d.text.Reset()
		d.toolCalls = 0
		if d.expectFollowup {
			// The answer after a tool result: no user turn.
			d.expectFollowup = false
			break
		}
		if d.detect {
			if !d.userTurn {
				d.startUserTurn(d.inputMs)
			}
			d.userTurn = false
			d.emit("input_audio_buffer.speech_stopped", map[string]any{"item_id": d.itemID, "audio_end_ms": d.inputMs}, nil)
			d.emit("input_audio_buffer.committed", map[string]any{"item_id": d.itemID}, nil)
		}
	}
}

func (d *duplex) record(r *pb.AudioToAudioResponse) {
	if d.phase == phaseActive {
		d.seq++
		r.Sequence = d.seq
		d.out <- r
		return
	}
	d.held = append(d.held, r)
}

func (d *duplex) modelText(t string) {
	if d.suppress || t == "" {
		return
	}
	d.modelSpeaks()
	d.text.WriteString(t)
	name := "response.audio_transcript.delta"
	if !d.wantAudio {
		name = "response.text.delta"
	}
	d.record(&pb.AudioToAudioResponse{Event: name, Meta: metaJSON(map[string]any{"delta": t})})
}

func (d *duplex) modelAudio(b64 string, rate int) {
	if d.suppress || !d.wantAudio {
		return
	}
	if d.phase == phaseIdle {
		if !d.speaking && time.Since(d.lastRespEnd) < drainMax {
			// Late audio of a reply that already ended.
			return
		}
		d.modelSpeaks()
	}
	pcm, err := float32Base64ToPCM16(b64)
	if err != nil {
		xlog.Warn(backendName+": dropping an audio delta", "error", err)
		return
	}
	if rate <= 0 {
		rate = outputRate
	}
	pcm = resamplePCM16(pcm, rate, d.outRate)
	d.lastAudioAt = time.Now()
	d.record(&pb.AudioToAudioResponse{Event: "response.audio.delta", Pcm: pcm, SampleRate: int32(d.outRate)})
}

func (d *duplex) modelListens() {
	if d.suppress {
		d.suppress = false
		d.speaking = false
		return
	}
	if d.speaking {
		d.modelTurnEnds()
	}
}

func (d *duplex) modelTurnEnds() {
	d.speaking = false
	if d.phase != phaseIdle && !d.turnDone {
		d.turnDone = true
		d.turnDoneAt = time.Now()
	}
}

func (d *duplex) toolCall(ev event) {
	if d.suppress {
		return
	}
	if ev.Error != "" || ev.Call == nil {
		xlog.Warn(backendName+": the model wrote a tool call the server could not parse", "error", ev.Error)
		return
	}
	d.modelSpeaks()
	args := string(ev.Call.Arguments)
	if args == "" || args == "null" {
		args = "{}"
	}
	// Arguments go as a JSON string, as in OpenAI's event.
	d.toolCalls++
	d.record(&pb.AudioToAudioResponse{Event: "response.function_call_arguments.done", Meta: metaJSON(map[string]any{
		"name":           ev.Call.Name,
		"arguments":      args,
		"call_id":        ev.ToolCallID,
		"return_call_id": true,
	})})
	// A reply with a call ends there: the client runs it and asks again.
	d.modelTurnEnds()
}

func (d *duplex) endResponse() {
	d.phase = phaseIdle
	d.held = nil
	d.turnDone = false
	d.padded = 0
	d.lastRespEnd = time.Now()
	d.text.Reset()
}

// step runs after every message and tick: it sends the next unit, pads with
// silence, and ends a finished reply.
func (d *duplex) step() error {
	now := time.Now()
	if d.phase == phaseActive && d.turnDone {
		quiet := d.lastAudioAt.Before(d.turnDoneAt) || now.Sub(d.lastAudioAt) >= drainIdle
		if (now.Sub(d.turnDoneAt) >= drainIdle && quiet) || now.Sub(d.turnDoneAt) >= drainMax {
			d.emit("response.done", map[string]any{"status": "completed", "text": d.text.String()}, nil)
			d.expectFollowup = d.toolCalls > 0
			d.endResponse()
		}
	}
	if d.s == nil || d.inFlight {
		return nil
	}
	var unit []byte
	switch {
	case len(d.inBuf) >= unitBytes:
		unit = d.inBuf[:unitBytes]
		d.inBuf = append([]byte(nil), d.inBuf[unitBytes:]...)
	case now.Sub(d.lastInput) >= padIdle && d.needsPadding():
		// No input is coming: feed silence, with what is left of the input
		// first, so the model can go on.
		unit = make([]byte, unitBytes)
		copy(unit, d.inBuf)
		d.inBuf = nil
		d.padded++
	default:
		return nil
	}
	return d.sendUnit(unit)
}

func (d *duplex) needsPadding() bool {
	if d.suppress {
		return true // a forced listen ends the speech the model had going
	}
	if d.phase != phaseActive || d.turnDone {
		return false
	}
	limit := maxReplyPad
	if !d.speaking {
		limit = d.cfg.maxPadUnits
	}
	if d.padded >= limit {
		if !d.speaking {
			// The model did not answer: end the reply empty.
			d.emit("response.done", map[string]any{"status": "completed", "text": ""}, nil)
			d.endResponse()
		}
		return false
	}
	return true
}

func (d *duplex) sendUnit(pcm []byte) error {
	d.units++
	input := map[string]any{
		"audio_base64": float32Base64(pcm16ToFloat32(pcm)),
		"input_id":     "unit_" + strconv.Itoa(d.units),
	}
	if d.suppress {
		input["force_listen"] = true
	}
	d.inFlight = true
	if err := d.s.send(map[string]any{"type": "input.append", "input": input}); err != nil {
		err = d.b.withExit(d.sc, err)
		d.fail("server_error", err.Error(), d.phase == phaseActive)
		return err
	}
	return nil
}
