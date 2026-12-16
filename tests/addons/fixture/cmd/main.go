// SPDX-License-Identifier: MIT
// This executable is a real protocol fixture, not a model backend.
package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "--localai-addon-v1" {
		os.Exit(2)
	}
	var config struct {
		Mode string `json:"mode"`
		// Effects names a file that makes the add-on's data durable: one line
		// per committed operation, and "<Effects>.applies" with one line per
		// apply request that reached the process, duplicates included. Empty
		// keeps the receipts in memory only.
		Effects        string `json:"effects"`
		ObservationLog string `json:"observationLog"`
		// Distro configures the "distro" mode as a distribution add-on: it
		// sets the branding at start (or, with brandOnKey, when it takes the key)
		// and, with a key, the registry credential and the backend. Empty
		// fields skip that step.
		Distro distroConfig `json:"distro"`
	}
	b, _ := os.ReadFile("fixture.json")
	_ = json.Unmarshal(b, &config)
	// "report-remote" and "report-silent" misbehave in the reported way of
	// passing the channels: the first reports an address that is not
	// loopback, the second never reports. Both must be refused by the owner.
	if h := os.Getenv(contract.EndpointHandleEnv); h != "" && (config.Mode == "report-remote" || config.Mode == "report-silent") { //nolint:forbidigo // the fixture reads the handle the owner passes, as an add-on does
		n, _ := strconv.ParseUint(h, 10, 64)
		f := os.NewFile(uintptr(n), "endpoint")
		if config.Mode == "report-remote" {
			_, _ = io.WriteString(f, "192.0.2.1:80\n")
			_ = f.Close()
		}
		time.Sleep(time.Minute)
		os.Exit(9)
	}
	// The startup channel and the listener come as the owner passes them on
	// this platform: descriptors 3 and 4, or named handles (Windows).
	parent, e := protocol.StartupChannel()
	if e != nil {
		os.Exit(3)
	}
	d := json.NewDecoder(parent)
	var startup addonruntime.Startup
	if d.Decode(&startup) != nil {
		os.Exit(3)
	}
	// The "orphan" mode ignores the closing of the startup channel, as a
	// misbehaving add-on would: only the owner's ledger can then stop it.
	if config.Mode != "orphan" {
		go func() {
			_, _ = io.Copy(io.Discard, io.MultiReader(d.Buffered(), parent))
			// The "graceful" mode needs a moment to release what it owns, as a
			// sandbox add-on does; it records that it got to finish.
			if config.Mode == "graceful" {
				time.Sleep(40 * time.Millisecond)
				_ = os.WriteFile("fixture.closed", []byte("ok"), 0600)
			}
			os.Exit(0)
		}()
	}
	_ = os.WriteFile("fixture.pid", []byte(strconv.Itoa(os.Getpid())), 0600)
	if config.Mode == "distro" && startup.DataDir != "" {
		// The package folder can be read-only; the data folder is the add-on's.
		_ = os.WriteFile(filepath.Join(startup.DataDir, "fixture.pid"), []byte(strconv.Itoa(os.Getpid())), 0600)
		// A test stops the add-on for good with this file: each start exits.
		if _, err := os.Stat(filepath.Join(startup.DataDir, "fixture.stop")); err == nil {
			os.Exit(4)
		}
	}
	// The data directory the owner passed is recorded as received, so a test
	// can assert what the startup object carried. Writing a probe file there
	// shows the add-on can use it.
	_ = os.WriteFile("fixture.datadir", []byte(startup.DataDir), 0600)
	if startup.DataDir != "" {
		_ = os.WriteFile(filepath.Join(startup.DataDir, "fixture.probe"), []byte("ok"), 0600)
	}
	// The host operation endpoint and credential, as received, so a test can
	// assert that an add-on the host does not name gets neither.
	_ = os.WriteFile("fixture.hostops", []byte(startup.HostEndpoint+"\n"+startup.HostCredential), 0600)
	// The "log" mode writes to its output streams, as an add-on that reports
	// what it does would; one line is far over any sane limit.
	if config.Mode == "log" {
		_, _ = fmt.Fprintln(os.Stdout, "hello from stdout")
		fmt.Fprintln(os.Stderr, "hello from stderr")
		_, _ = fmt.Fprintln(os.Stdout, strings.Repeat("x", 20000))
		_, _ = fmt.Fprint(os.Stdout, "no newline at the end")
	}
	if config.Mode == "exit-start" {
		os.Exit(4)
	}
	if config.Mode == "env-check" && (os.Getenv("LOCALAI_RUNTIME_TEST_SECRET") != "" || os.Getenv("HTTP_PROXY") != "" || !exactEnvironment()) { //nolint:forbidigo // the fixture checks the exact environment the host gives a child
		os.Exit(5)
	}
	listener, e := protocol.Listener()
	if e != nil {
		os.Exit(6)
	}
	var mu sync.Mutex
	receipts := map[string]contract.Receipt{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+startup.Credential)) != 1 || r.Header.Get("X-LocalAI-Incarnation") != startup.Registration.Incarnation {
			http.Error(w, "denied", 401)
			return
		}
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "invalid request", 400)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, startup.Limits.EnvelopeBytes)
		defer func() { _ = r.Body.Close() }()
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		read := func(v any) bool {
			if decoder.Decode(v) != nil || decoder.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", 400)
				return false
			}
			return true
		}
		valid := func(v contract.Envelope, scope string) bool {
			if v.Validate(time.Now(), startup.Limits) != nil || v.Authority.Scope != scope || v.Request.AddonID != startup.Registration.AddonID || v.Request.Generation != startup.Registration.Generation {
				http.Error(w, "invalid authority", 403)
				return false
			}
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/health":
			if config.Mode == "never-ready" {
				http.Error(w, "starting", 503)
				return
			}
			reg := startup.Registration
			switch config.Mode {
			case "forged":
				reg.Capabilities.Tools = []string{"forged"}
			case "nonloopback":
				reg.Endpoint = "http://192.0.2.1:80"
			case "stale":
				reg.Incarnation = "stale"
			case "wrong-version":
				reg.Protocol = 2
			}
			_ = json.NewEncoder(w).Encode(reg)
		case "/act":
			// An action tool: it answers for the actor of the envelope and says
			// the scope it ran under. The action "slow" waits for the caller to give up.
			var v contract.Envelope
			if !read(&v) || !valid(v, "act") {
				return
			}
			var args struct {
				Slow bool `json:"slow"`
			}
			_ = json.Unmarshal(v.Request.Arguments, &args)
			if args.Slow {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
			payload, _ := json.Marshal(map[string]any{"actor": v.Authority.Actor.UserID, "scope": v.Authority.Scope, "arguments": v.Request.Arguments})
			_ = json.NewEncoder(w).Encode(contract.Result{Payload: payload})
		case "/read", "/preview":
			var v contract.Envelope
			if !read(&v) || !valid(v, r.URL.Path[1:]) {
				return
			}
			if config.Mode == "execution-status" && r.URL.Path == "/read" {
				// Record the authenticated envelope in a private test artifact, not
				// in the status payload (whose schema is deliberately closed).
				b, _ := json.Marshal(struct {
					Incarnation string            `json:"incarnation"`
					Envelope    contract.Envelope `json:"envelope"`
				}{startup.Registration.Incarnation, v})
				noteLine(config.ObservationLog, string(b))
				if string(v.Request.Arguments) != `{"tool":"health"}` && string(v.Request.Arguments) != `{"tool":"inspect"}` {
					http.Error(w, "wrong status tool", 400)
					return
				}
				_ = json.NewEncoder(w).Encode(contract.Result{Payload: json.RawMessage(`{"readiness":"available","isolation":"isolated"}`)})
				return
			}
			// "distro": the tool "host" sends the named host operation, in the
			// background, and answers with the reply of the host.
			if config.Mode == "distro" && r.URL.Path == "/read" {
				// The tool "setup-key" is what the setup page sends: the key
				// the person typed.
				var key struct {
					Tool string `json:"tool"`
					Key  string `json:"key"`
				}
				if json.Unmarshal(v.Request.Arguments, &key) == nil && key.Tool == "setup-key" {
					payload, _ := json.Marshal(map[string]string{"outcome": config.Distro.configure(startup, key.Key)})
					_ = json.NewEncoder(w).Encode(contract.Result{Payload: payload})
					return
				}
				reply, err := hostCall(startup, v.Request.Arguments)
				if err != nil {
					http.Error(w, "host call failed", 500)
					return
				}
				_ = json.NewEncoder(w).Encode(contract.Result{Payload: reply})
				return
			}
			if v.Request.Action == "delay" {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(time.Second):
				}
			}
			if r.URL.Path == "/preview" {
				_ = json.NewEncoder(w).Encode(contract.Preview{OperationID: v.Request.OperationID, Revision: contract.Revision{Schema: 1, Data: 1}, ExpiresAt: time.Now().Add(time.Minute), Summary: json.RawMessage(`{"rows":1}`)})
				return
			}
			payload, _ := json.Marshal(map[string]any{"actor": v.Authority.Actor.UserID, "arguments": v.Request.Arguments})
			result := contract.Result{Payload: payload}
			// The tool "export" answers with a file result, and the owner
			// turns it into a private artifact.
			var tool struct {
				Tool string `json:"tool"`
			}
			if json.Unmarshal(v.Request.Arguments, &tool) == nil && tool.Tool == "export" {
				result.Outputs = []contract.OutputDescription{{Handle: "report", Name: "report.txt", MediaType: "text/plain", Size: int64(len("fixture\n"))}}
			}
			_ = json.NewEncoder(w).Encode(result)
		case "/apply":
			var v addonruntime.ApplyRequest
			if !read(&v) || !valid(v.Envelope, "apply") {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			id := v.Envelope.Request.OperationID
			noteLine(config.Effects+".applies", id)
			receipt, ok := lookup(config.Effects, receipts, id)
			fresh := !ok
			if fresh {
				receipt = contract.Receipt{OperationID: id, State: contract.ReceiptCommitted, Revision: contract.Revision{Schema: v.Revision.Schema, Data: v.Revision.Data + 1}}
				receipts[id] = receipt
				noteLine(config.Effects, id)
			}
			// "lose-reply": the change is committed and the connection is
			// dropped before the reply, as a crash or a network cut would.
			if fresh && config.Mode == "lose-reply" {
				if conn, _, e := w.(http.Hijacker).Hijack(); e == nil {
					_ = conn.Close()
					return
				}
			}
			_ = json.NewEncoder(w).Encode(receipt)
		case "/receipt":
			var v addonruntime.ReceiptRequest
			if !read(&v) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			receipt, ok := lookup(config.Effects, receipts, v.OperationID)
			if !ok {
				receipt = contract.Receipt{OperationID: v.OperationID, State: contract.ReceiptUnknown}
			}
			_ = json.NewEncoder(w).Encode(receipt)
		case "/output":
			var v addonruntime.OutputRequest
			if !read(&v) || !valid(v.Envelope, "output") {
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(200)
			if v.Handle == "slow" {
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return
			}
			if v.Handle == "oversized" {
				for n := int64(0); n <= startup.Limits.ArtifactBytes; n++ {
					if _, e := w.Write([]byte{'x'}); e != nil {
						return
					}
				}
				return
			}
			_, _ = io.WriteString(w, "fixture\n")
		default:
			http.NotFound(w, r)
		}
	})
	if config.Mode == "distro" {
		go config.Distro.boot(startup)
	}
	if config.Mode == "crash" {
		go func() { time.Sleep(100 * time.Millisecond); os.Exit(7) }()
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second, ReadTimeout: 2 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 16 << 10}
	_ = server.Serve(listener)
}

// hostCall posts one host operation under an ID the host holds no request
// for, as an add-on does for a System operation.
func hostCall(startup addonruntime.Startup, arguments json.RawMessage) (json.RawMessage, error) {
	var a struct {
		Op        string          `json:"op"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(arguments, &a); err != nil {
		return nil, err
	}
	return hostSend(startup, a.Op, a.Arguments)
}

var hostCalls atomic.Int64

// hostSend posts one host operation. Every call has its own ID, so a repeated
// read is not answered from the host's memory of an earlier one.
func hostSend(startup addonruntime.Startup, op string, arguments json.RawMessage) (json.RawMessage, error) {
	id := fmt.Sprintf("distro-%d-%d", os.Getpid(), hostCalls.Add(1))
	body, err := json.Marshal(contract.HostRequest{OperationID: id, Op: op, Arguments: arguments})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, startup.HostEndpoint+"/host", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(contract.HostCredentialHeader, startup.HostCredential)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(io.LimitReader(resp.Body, startup.Limits.PayloadBytes))
}

// exactEnvironment reports whether the environment is LANG and TZ, plus only
// what the owner adds to pass the channels as handles and, on Windows, the
// system folder and the temporary folder.
func exactEnvironment() bool {
	allowed := map[string]bool{"LANG": true, "TZ": true, contract.StartupHandleEnv: true, contract.EndpointHandleEnv: true, contract.ChannelEnv: true}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"SYSTEMROOT", "TMP", "TEMP"} {
			allowed[k] = true
		}
	}
	n := 0
	for _, kv := range os.Environ() { //nolint:forbidigo // the fixture checks the exact environment the host gives a child
		k, _, _ := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			k = strings.ToUpper(k) // Windows names are not case sensitive
		}
		if !allowed[k] {
			return false
		}
		if k == "LANG" || k == "TZ" {
			n++
		}
	}
	return n == 2
}

// noteLine appends one line to a durable log. An empty path keeps nothing.
func noteLine(path, line string) {
	if path == "" || path == ".applies" {
		return
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600) // #nosec G304 -- test harness reads files it created in its own work directory
	if e != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Sync()
	_ = f.Close()
}

// lookup finds the receipt of an operation, in memory and then in the durable
// log, so that a restarted process still knows what it committed.
func lookup(path string, memory map[string]contract.Receipt, id string) (contract.Receipt, bool) {
	if r, ok := memory[id]; ok {
		return r, true
	}
	if path == "" {
		return contract.Receipt{}, false
	}
	b, e := os.ReadFile(path) // #nosec G304 -- test harness reads files it created in its own work directory
	if e != nil {
		return contract.Receipt{}, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if line == id {
			return contract.Receipt{OperationID: id, State: contract.ReceiptCommitted, Revision: contract.Revision{Schema: 1, Data: 1}}, true
		}
	}
	return contract.Receipt{}, false
}

// distroConfig is what a distribution add-on knows from its image: where the
// key file is, the registry it unlocks, the backend to install with it and its
// brand.
type distroConfig struct {
	KeyFile  string `json:"keyFile"`
	Registry string `json:"registry"`
	Username string `json:"username"`
	Backend  string `json:"backend"`
	Brand    string `json:"brand"`
	// BrandOnKey sets the brand when the key is accepted instead of at each
	// start, so a test sees the look change at activation.
	BrandOnKey bool `json:"brandOnKey"`
	// Logo adds a small logo to the brand.
	Logo bool `json:"logo"`
}

// logoPNG is a valid 1x1 image: the host checks the bytes against the type.
var logoPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xff\xff?\x00\x05\xfe\x02\xfe\xa7\x9a\xa0\xa0\x00\x00\x00\x00IEND\xaeB`\x82")

// brandArguments are the arguments of branding.set.
func (d distroConfig) brandArguments() json.RawMessage {
	layer := map[string]any{"name": d.Brand, "tagline": "Set up by " + d.Brand}
	if d.Logo {
		layer["assets"] = map[string]any{"logo": map[string]any{"mediaType": "image/png", "data": logoPNG}}
	}
	args, _ := json.Marshal(layer)
	return args
}

// boot is the work of a distribution add-on at each start: the brand, then,
// when the key file is there, everything the key gives, with nobody asked.
func (d distroConfig) boot(startup addonruntime.Startup) {
	if d.Brand != "" && !d.BrandOnKey {
		d.note(startup, "branding.set: "+outcome(retryHost(startup, "branding.set", d.brandArguments())))
	}
	if d.KeyFile == "" {
		return
	}
	key, err := os.ReadFile(d.KeyFile)
	if err != nil {
		d.note(startup, "no key file")
		return
	}
	d.note(startup, "key file: "+d.configure(startup, strings.TrimSpace(string(key))))
}

// configure stores the key as the registry credential, installs the backend
// (a host that refuses node-bound operations answers conflict, or unknown_op
// when it never granted them, and the setup goes on) and completes the setup. It answers what happened, for the page and the log.
func (d distroConfig) configure(startup addonruntime.Startup, key string) string {
	if key == "" {
		return "empty key"
	}
	args, _ := json.Marshal(map[string]string{"host": d.Registry, "username": d.Username, "password": key})
	if err := retryHost(startup, "credentials.set", args); err != nil {
		return "credentials.set: " + err.Error()
	}
	if d.Backend != "" {
		args, _ = json.Marshal(map[string]string{"name": d.Backend})
		if err := retryHost(startup, "backends.install", args); err != nil && !strings.Contains(err.Error(), "conflict") && !strings.Contains(err.Error(), "unknown_op") {
			return "backends.install: " + err.Error()
		}
	}
	if d.Brand != "" && d.BrandOnKey {
		if err := retryHost(startup, "branding.set", d.brandArguments()); err != nil {
			return "branding.set: " + err.Error()
		}
	}
	if err := retryHost(startup, "setup.complete", json.RawMessage(`{}`)); err != nil {
		return "setup.complete: " + err.Error()
	}
	return "configured"
}

// note appends one line to fixture.distro in the data folder, for a test.
func (d distroConfig) note(startup addonruntime.Startup, line string) {
	if startup.DataDir != "" {
		noteLine(filepath.Join(startup.DataDir, "fixture.distro"), line)
	}
}

// retryHost calls an operation until it succeeds, retrying the answers that
// say "later": an upgrade that has not committed, a host still starting.
func retryHost(startup addonruntime.Startup, op string, arguments json.RawMessage) error {
	var last error
	for range 120 {
		raw, err := hostSend(startup, op, arguments)
		if err == nil {
			var reply contract.HostResponse
			if err = json.Unmarshal(raw, &reply); err == nil && reply.Error == nil {
				return nil
			}
			if err == nil {
				err = fmt.Errorf("%s: %s", reply.Error.Code, reply.Error.Message)
				if reply.Error.Code != contract.HostNotCommitted && reply.Error.Code != contract.HostUnavailable {
					return err
				}
			}
		}
		last = err
		time.Sleep(500 * time.Millisecond)
	}
	return last
}

func outcome(err error) string {
	if err != nil {
		return err.Error()
	}
	return "ok"
}
