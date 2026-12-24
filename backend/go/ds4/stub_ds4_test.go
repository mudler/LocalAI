//go:build !windows

package main

// A fake ds4-server for the tests. The test binary runs itself as
// ds4-server when DS4_STUB_MODE is set, so no model and no GPU are needed.
// It serves on 127.0.0.1:<--port>:
//
//	ok          answers GET /v1/models; POST /stub/crash makes it print a
//	            reason and exit with status 9
//	family      like ok, and starts a child of its own (an engine stand-in)
//	            in its process group
//	startfail   prints a reason on stderr and exits with status 3
//	neverready  answers GET /v1/models with 503
//	stubborn    like ok, but ignores SIGTERM, so only SIGKILL stops it
//
// With DS4_STUB_NORESTART set, a start that finds the file DS4_STUB_MARK,
// which /stub/crash creates, fails instead; with DS4_STUB_RESTART_DELAY (a
// Go duration) set, it waits that long before it binds its port.
//
// Once it serves, it prints ds4-server's "MMDD HH:MM:SS ds4-server:
// listening on http://HOST:PORT" on stderr. DS4_STUB_LISTEN_DELAY (a Go
// duration) prints it that long later, after "said listening" in
// DS4_STUB_LOG, and DS4_STUB_SILENT never prints it. With DS4_STUB_SNIPPET
// set, /stub/crash first prints upstream's invalid tool call warnings for
// each of stubSnippetTexts, whose snippets span several lines, each followed
// by the log line of the request that ends after them.
//
// In every mode that serves, POST /v1/chat/completions and /v1/completions
// answer like ds4-server, streamed or not: a chat with tools gets a tool
// call, and one that does not turn thinking off gets reasoning. The content
// of the last message (or the prompt) picks an odd answer:
//
//	no done   a stream that ends without data: [DONE]
//	slow      a token every 50 ms until the client goes away, then
//	          "disconnected" in DS4_STUB_LOG
//	die       a stream cut by the server exiting, with a reason on stderr
//	route lost  a stream that sends a token, then the error event of an
//	          incomplete distributed route
//
// With DS4_STUB_ROUTE (a Go duration) set, a request in that time after the
// stub serves is refused as ds4-server refuses one while the workers of a
// distributed model do not cover every layer, and "route incomplete" goes
// to DS4_STUB_LOG: a 500, or with DS4_STUB_ROUTE_SSE set a stream's error
// event after the headers.
//
// Each start appends "pid <pid>", "argv <args>", "env <value of
// DS4_STUB_ECHO>" and "profile <value of DS4_EXPERT_PROFILE>" to
// DS4_STUB_LOG; the family mode also "engine <pid>".
// Each request appends "auth <Authorization header>" and "body <body>".
//
// Run with --dump-tokens, the binary is the ds4 command line tool instead:
// it reads the --prompt-file as ds4 does (seeking to its end first, which a
// pipe refuses) and prints one id per character, its code point, then a
// line per token. DS4_STUB_TOKENS=malformed prints a broken list, and
// DS4_STUB_TOKENS=fail exits with status 1. It appends "cli <args>" and
// "cli profile <value of DS4_EXPERT_PROFILE>" to DS4_STUB_LOG, and on Linux
// "stdin <where fd 0 points>".
//
// Run as lib/ld.so (a link to the test binary), it is the package's loader:
// it appends "loader <args>" and "ldpath <LD_LIBRARY_PATH>" to DS4_STUB_LOG,
// then runs its first argument with the rest, as ld.so does.

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "ld.so" && len(os.Args) > 1 {
		stubLog("loader " + strings.Join(os.Args[1:], " "))
		stubLog("ldpath " + os.Getenv("LD_LIBRARY_PATH"))
		err := syscall.Exec(os.Args[1], os.Args[1:], os.Environ())
		fmt.Fprintln(os.Stderr, "ld.so:", err)
		os.Exit(127)
	}
	if mode := os.Getenv("DS4_STUB_MODE"); mode != "" {
		runStub(mode, os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

func stubArg(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func stubLog(s string) {
	p := os.Getenv("DS4_STUB_LOG")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(f, s)
	_ = f.Close()
}

func runStub(mode string, args []string) {
	for _, a := range args {
		if a == "--dump-tokens" {
			runStubCLI(args)
			return
		}
	}
	if mode == "sleeper" {
		time.Sleep(time.Hour)
		os.Exit(0)
	}
	stubLog(fmt.Sprintf("pid %d", os.Getpid()))
	stubLog("argv " + strings.Join(args, " "))
	stubLog("env " + os.Getenv("DS4_STUB_ECHO"))
	stubLog("profile " + os.Getenv("DS4_EXPERT_PROFILE"))
	mark := os.Getenv("DS4_STUB_MARK")
	switch mode {
	case "startfail":
		fmt.Fprintln(os.Stderr, "ds4-server: loading the model...")
		fmt.Fprintln(os.Stderr, "ds4-server: this model needs 160 GB of memory, 64 GB available")
		os.Exit(3)
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
	case "family":
		self, _ := os.Executable()
		cmd := exec.Command(self)
		cmd.Env = append(os.Environ(), "DS4_STUB_MODE=sleeper")
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		stubLog(fmt.Sprintf("engine %d", cmd.Process.Pid))
	}
	if mark != "" {
		if _, err := os.Stat(mark); err == nil {
			if os.Getenv("DS4_STUB_NORESTART") != "" {
				fmt.Fprintln(os.Stderr, "ds4-server: cannot map the model file")
				os.Exit(4)
			}
			if d, err := time.ParseDuration(os.Getenv("DS4_STUB_RESTART_DELAY")); err == nil {
				time.Sleep(d)
			}
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if mode == "neverready" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-v4-flash","object":"model"}]}`)
	})
	mux.HandleFunc("POST /stub/crash", func(w http.ResponseWriter, r *http.Request) {
		if mark != "" {
			_ = os.WriteFile(mark, []byte("1"), 0o600)
		}
		if os.Getenv("DS4_STUB_SNIPPET") != "" {
			for i, text := range stubSnippetTexts {
				// As upstream: the first 300 bytes of the answer, then up to
				// 500 from the tool call on, each printed with %.*s, which
				// stops at a NUL byte.
				ctx := fmt.Sprintf("ctx=0..%d tools", 42+i)
				dsml := text[strings.Index(text, "<tool_call>"):]
				stubServerLog(fmt.Sprintf("ds4-server: chat %s invalid tool call returned as assistant text finish=stop [text_len=%d saw_start=1 saw_end=0 text_snippet: %s]", ctx, len(text), stubPrintf(text, 300)))
				stubServerLog(fmt.Sprintf("ds4-server: chat %s invalid tool call dsml_snippet: %s", ctx, stubPrintf(dsml, 500)))
				stubServerLog(fmt.Sprintf("ds4-server: chat %s done", ctx))
			}
			// The log goes on past the 500 bytes the backend drops after a
			// tool call's snippet.
			for i := range 8 {
				stubServerLog(fmt.Sprintf("ds4-server: chat ctx=0..%d prefill 4096 tokens in 1.2 s, generation 256 tokens in 3.4 s", 50+i))
			}
			// Upstream's summary of an answer's tool calls, as
			// log_tool_calls_summary prints it: once with a name the model
			// wrote over two lines, once on one line.
			stubServerLog("ds4-server: tool calls ctx=chat n=2 raw_tool_text=0 ids=[call_STUBID1,call_STUBID2] names=[get_weather,SNIPPET-ANSWER first\nSNIPPET-ANSWER second]")
			stubServerLog("ds4-server: chat ctx=0..60 done")
			stubServerLog("ds4-server: tool calls ctx=chat n=1 raw_tool_text=1 ids=[call_STUBID3] names=[SNIPPET-ANSWER]")
		}
		fmt.Fprintln(os.Stderr, "ds4-server: CUDA error: an illegal memory access was encountered")
		os.Exit(9)
	})
	mux.HandleFunc("POST /v1/chat/completions", stubCompletion(true))
	mux.HandleFunc("POST /v1/completions", stubCompletion(false))
	host, port := stubArg(args, "--host"), stubArg(args, "--port")
	l, err := net.Listen("tcp", host+":"+port)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	listening := "ds4-server: listening on http://" + host + ":" + port
	switch d, err := time.ParseDuration(os.Getenv("DS4_STUB_LISTEN_DELAY")); {
	case os.Getenv("DS4_STUB_SILENT") != "":
	case err == nil:
		go func() {
			time.Sleep(d)
			stubLog("said listening")
			stubServerLog(listening)
		}()
	default:
		stubServerLog(listening)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	stubServing = time.Now()
	if err := srv.Serve(l); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// stubSnippetTexts are answers with an invalid tool call, each holding
// SNIPPET-ANSWER: one whose text looks like ds4-server's log (a line that
// starts with a log time stamp, and the marker of the other snippet), one
// longer than the 300 bytes of the first snippet, one with Windows line
// ends, one with a terminal's colour codes, and one with a NUL byte.
var stubSnippetTexts = []string{
	"SNIPPET-ANSWER one\n0102 15:04:05 SNIPPET-ANSWER looks like a log line\n" +
		"<tool_call>SNIPPET-ANSWER text_snippet: SNIPPET-ANSWER\n0102 15:04:05 SNIPPET-ANSWER</tool_call>",
	"Here it is:\n<tool_call>" + strings.Repeat("SNIPPET-ANSWER line\n", 40) + "</tool_call>",
	"SNIPPET-ANSWER a\r\nSNIPPET-ANSWER b\r\n<tool_call>SNIPPET-ANSWER\r\nSNIPPET-ANSWER\r\nSNIPPET-ANSWER</tool_call>",
	"\x1b[1mSNIPPET-ANSWER bold\x1b[0m\n<tool_call>\x1b[31mSNIPPET-ANSWER\x1b[0m\nSNIPPET-ANSWER</tool_call>",
	"SNIPPET-ANSWER x\x00 SNIPPET-ANSWER\n<tool_call>SNIPPET-ANSWER\nSNIPPET-ANSWER</tool_call>",
}

// stubPrintf is what C's printf prints of s with "%.*s" and precision limit.
func stubPrintf(s string, limit int) string {
	s = s[:min(len(s), limit)]
	if i := strings.IndexByte(s, 0); i >= 0 {
		return s[:i]
	}
	return s
}

// stubServing is when the stub began to serve.
var stubServing time.Time

// stubRouteError is ds4-server's error for an incomplete route.
const stubRouteError = "distributed route incomplete: missing layer 20"

// stubErrorEvent writes ds4-server's error event of a stream.
func stubErrorEvent(w http.ResponseWriter, msg string) {
	_, _ = io.WriteString(w, `event: error`+"\n"+`data: {"error":{"message":"`+msg+`","type":"server_error"}}`+"\n\n")
	w.(http.Flusher).Flush()
}

// stubServerLog prints a line as ds4-server's server_log does.
func stubServerLog(s string) {
	fmt.Fprintln(os.Stderr, time.Now().Format("0102 15:04:05")+" "+s)
}

func stubCompletion(chat bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stubLog("auth " + r.Header.Get("Authorization"))
		stubLog("body " + string(body))
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		key, _ := req["prompt"].(string)
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 0 {
			if m, ok := msgs[len(msgs)-1].(map[string]any); ok {
				key, _ = m["content"].(string)
			}
		}
		stream, _ := req["stream"].(bool)
		_, tools := req["tools"]
		think := req["think"] != false
		if d, err := time.ParseDuration(os.Getenv("DS4_STUB_ROUTE")); err == nil && time.Since(stubServing) < d {
			stubLog("route incomplete")
			if stream && os.Getenv("DS4_STUB_ROUTE_SSE") != "" {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, ": prefill\n\n")
				stubErrorEvent(w, stubRouteError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"message":"`+stubRouteError+`","type":"invalid_request_error"}}`+"\n")
			return
		}
		switch key {
		case "route lost":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"Hel"}}]}`+"\n\n")
			stubErrorEvent(w, stubRouteError)
			return
		case "slow":
			stubSlow(w, r)
			return
		case "die":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"Hel"}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			fmt.Fprintln(os.Stderr, "ds4-server: CUDA error: out of memory")
			os.Exit(9)
		}
		if stream {
			stubStream(w, chat, tools, think, key != "no done")
		} else {
			stubJSON(w, chat, tools, think)
		}
	}
}

func stubJSON(w http.ResponseWriter, chat, tools, think bool) {
	w.Header().Set("Content-Type", "application/json")
	usage := `"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}`
	if !chat {
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"text":" Paris.","finish_reason":"stop"}],`+usage+`}`)
		return
	}
	msg := `{"role":"assistant","content":"Hello there."`
	if think {
		msg += `,"reasoning_content":"The user greets me."`
	}
	if tools {
		msg = `{"role":"assistant","content":"","reasoning_content":"I need the weather.","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]`
	}
	_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":`+msg+`},"finish_reason":"stop"}],`+usage+`}`)
}

func stubStream(w http.ResponseWriter, chat, tools, think, done bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(s string) {
		_, _ = io.WriteString(w, "data: "+s+"\n\n")
		w.(http.Flusher).Flush()
	}
	if !chat {
		for _, t := range []string{" Pa", "ris."} {
			send(`{"choices":[{"index":0,"text":"` + t + `"}]}`)
		}
	} else {
		send(`{"choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`)
		if think {
			send(`{"choices":[{"index":0,"delta":{"reasoning_content":"Thinking."}}]}`)
		}
		if tools {
			send(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`)
			send(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]}}]}`)
			send(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]}}]}`)
		} else {
			for _, t := range []string{"Hello", " there."} {
				send(`{"choices":[{"index":0,"delta":{"content":"` + t + `"}}]}`)
			}
		}
		send(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	}
	if !done {
		return
	}
	send(`{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`)
	send("[DONE]")
}

func stubSlow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	for {
		select {
		case <-r.Context().Done():
			stubLog("disconnected")
			return
		case <-time.After(50 * time.Millisecond):
		}
		if _, err := io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"tok "}}]}`+"\n\n"); err != nil {
			stubLog("disconnected")
			return
		}
		w.(http.Flusher).Flush()
	}
}

func runStubCLI(args []string) {
	stubLog("cli " + strings.Join(args, " "))
	stubLog("cli profile " + os.Getenv("DS4_EXPERT_PROFILE"))
	if target, err := os.Readlink("/proc/self/fd/0"); err == nil {
		stubLog("stdin " + target)
	}
	switch os.Getenv("DS4_STUB_TOKENS") {
	case "fail":
		fmt.Fprintln(os.Stderr, "ds4: failed to open the model")
		os.Exit(1)
	case "malformed":
		fmt.Println("[72, 105,")
		os.Exit(0)
	}
	f, err := os.Open(stubArg(args, "--prompt-file"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ds4: failed to open prompt file")
		os.Exit(2)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		fmt.Fprintln(os.Stderr, "ds4: failed to seek prompt file")
		os.Exit(2)
	}
	_, _ = f.Seek(0, io.SeekStart)
	text, _ := io.ReadAll(f)
	ids := []string{}
	for _, c := range string(text) {
		ids = append(ids, strconv.Itoa(int(c)))
	}
	fmt.Println("[" + strings.Join(ids, ", ") + "]")
	for _, c := range string(text) {
		fmt.Printf("%6d  %c\n", c, c)
	}
	os.Exit(0)
}
