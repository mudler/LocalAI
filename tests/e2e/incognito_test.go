package e2e_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The proof of incognito mode. A chat (and a chat with a saved agent) sends a
// unique sentinel to the model; afterwards every place the server could keep
// it is scanned: the files under the data path (databases, traces, the
// workspace, the collections), the generated-content directory, the model
// directory (prompt caches), the traces in memory and the log the server
// wrote meanwhile. The same scan finds the sentinel of a normal chat, so a
// scan that looks in the wrong place cannot pass by accident.
//
// This test guards the stores added later: a new place that keeps content
// must ask privacy.Allows, or the zero-retention case fails here.
var _ = Describe("Incognito chats keep nothing", Label("Chats", "Incognito"), func() {
	var logs *logCapture

	BeforeEach(func() {
		cfg := localAIApp.ApplicationConfig()
		was := cfg.EnableTracing
		cfg.EnableTracing = true
		DeferCleanup(func() { cfg.EnableTracing = was })
		// The chats keep what they send to the model, so the scan covers it.
		capture := cfg.ChatTraceCapture
		cfg.ChatTraceCapture = true
		DeferCleanup(func() { cfg.ChatTraceCapture = capture })
		logs = captureLogs()
		DeferCleanup(logs.stop)
	})

	It("finds the sentinel of a normal chat, so the scan looks in the right places", func() {
		sentinel := newSentinel("NORMAL")
		id := chatsCreate()
		chatsSend(id, "Repeat exactly: "+sentinel)
		Eventually(func() bool { return chatsIdle(id) }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		places := sentinelPlaces(sentinel, logs)
		Expect(places).To(ContainElement(ContainSubstring(".trace")), "the trace of the chat is kept and scanned")
		Eventually(func() []string { return sentinelPlaces(sentinel, logs) }, 10*time.Second, 200*time.Millisecond).Should(And(
			ContainElement(ContainSubstring("backend-logs")),
			ContainElement(ContainSubstring(backendTempDir)),
		), "the mock backend prints the request: its log and its raw output are scanned")
	})

	// The client of the backend hides the output, so this holds for every call.
	// The table takes calls that no chat makes.
	DescribeTable("the backend output of a zero-retention call is not kept",
		func(path string, body func(text string) map[string]any) {
			url := strings.TrimSuffix(apiURL, "/v1") + path
			// Control: at the normal level the output is found on disk.
			normal := newSentinel("CALL")
			code, out := incognitoDo(http.MethodPost, url, body(normal), "")
			Expect(code).To(Equal(http.StatusOK), string(out))
			Eventually(func() []string { return sentinelPlaces(normal, logs) }, 10*time.Second, 200*time.Millisecond).Should(And(
				ContainElement(ContainSubstring("backend-logs")),
				ContainElement(ContainSubstring(backendTempDir)),
			))

			sentinel := newSentinel("ZCALL")
			code, out = incognitoDo(http.MethodPost, url, body(sentinel), privacy.NameZeroRetention)
			Expect(code).To(Equal(http.StatusOK), string(out))
			// The raw output is emptied a moment after it is written.
			Eventually(func() []string { return sentinelPlaces(sentinel, logs) }, 5*time.Second, 200*time.Millisecond).Should(BeEmpty())
			Consistently(func() []string { return sentinelPlaces(sentinel, logs) }, 3*time.Second, 500*time.Millisecond).Should(BeEmpty())
		},
		Entry("tokenize", "/v1/tokenize", func(t string) map[string]any { return map[string]any{"model": "mock-model", "content": t} }),
		Entry("embeddings", "/v1/embeddings", func(t string) map[string]any { return map[string]any{"model": "mock-model", "input": t} }),
		Entry("rerank", "/v1/rerank", func(t string) map[string]any {
			return map[string]any{"model": "mock-model", "query": t, "documents": []string{"a", "b"}, "top_n": 1}
		}),
		Entry("speech", "/v1/audio/speech", func(t string) map[string]any { return map[string]any{"model": "mock-model", "input": t} }),
	)

	DescribeTable("a zero-retention chat leaves the sentinel nowhere and keeps the usage counter",
		func(withAgent bool) {
			sentinel := newSentinel("ZERO")
			before := usageRequests()
			body := map[string]any{"model": "mock-model"}
			if withAgent {
				body["agent_id"] = agCreateAgent(agObj{"name": "incognito-" + strings.ToLower(sentinel[len(sentinel)-8:]), "instructions": "Answer briefly."})
			}
			id := incognitoCreate(body, privacy.NameZeroRetention)
			incognitoSend(id, "Repeat exactly: "+sentinel, privacy.NameZeroRetention)
			Eventually(func() bool { return chatsIdle(id) }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())

			// The chat answered: the sentinel is in its transcript, in memory.
			Expect(userTexts(chatsTranscript(id))).To(ContainElement(ContainSubstring(sentinel)))
			// It is not listed.
			_, list := chatsDo(http.MethodGet, chatsBase()+"?limit=200", nil)
			Expect(string(list)).NotTo(ContainSubstring(id))

			Eventually(func() []string { return sentinelPlaces(sentinel, logs) }, 5*time.Second, 200*time.Millisecond).Should(BeEmpty())
			Eventually(usageRequests, 10*time.Second, 200*time.Millisecond).Should(BeNumerically(">", before), "the usage counter of the request is kept")

			// Discarding the chat ends it.
			code, _ := chatsDo(http.MethodDelete, chatsBase()+"/"+id, nil)
			Expect(code).To(Equal(http.StatusOK))
			code, _ = chatsDo(http.MethodGet, chatsBase()+"/"+id, nil)
			Expect(code).To(Equal(http.StatusNotFound))
			Expect(sentinelPlaces(sentinel, logs)).To(BeEmpty())
		},
		Entry("plain chat", false),
		Entry("chat with a saved agent", true),
	)

	It("keeps memory away from a memory-off chat, and a later chat cannot read its sentinel", func() {
		if code, body := chatsDo(http.MethodGet, chatsBase()+"/files", nil); code != http.StatusOK {
			Skip("files are off on this server, so there is no memory: " + string(body))
		}
		note := newSentinel("NOTE")
		putHomeFile("/Memory/index.md", "- "+note+"\n")
		DeferCleanup(func() {
			chatsDo(http.MethodDelete, chatsBase()+"/files?path="+url.QueryEscape("/Memory/index.md"), nil)
		})

		// Control: a normal chat reads the note, so the model request has it.
		id := chatsCreate()
		chatsSend(id, "hello")
		Eventually(func() bool { return chatsIdle(id) }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		Expect(tracesContain(note)).To(BeTrue(), "a normal chat reads the memory note")
		clearTraces()

		secret := newSentinel("MEMOFF")
		mid := incognitoCreate(map[string]any{"model": "mock-model"}, privacy.NameMemoryOff)
		incognitoSend(mid, "Remember this for later: "+secret, privacy.NameMemoryOff)
		Eventually(func() bool { return chatsIdle(mid) }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		// memory-off keeps traces, so the request is there: without the note.
		Expect(tracesContain(secret)).To(BeTrue(), "memory-off keeps its traces")
		Expect(tracesContain(note)).To(BeFalse(), "a memory-off chat does not read memory")
		code, _ := chatsDo(http.MethodDelete, chatsBase()+"/"+mid, nil)
		Expect(code).To(Equal(http.StatusOK))

		// Nothing of it reached memory: no note has the secret, and the next
		// normal chat does not get it in its prompt.
		Expect(homeFilesContain("/Memory", secret)).To(BeFalse())
		clearTraces()
		later := chatsCreate()
		chatsSend(later, "what did I ask you to remember?")
		Eventually(func() bool { return chatsIdle(later) }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		Expect(tracesContain(note)).To(BeTrue(), "the later chat reads memory")
		Expect(tracesContain(secret)).To(BeFalse(), "the later chat cannot recall the memory-off sentinel")
	})

	// A workflow run keeps its received data, the inputs and outputs of its
	// steps and its Inbox rows in the store beside the triggers. At zero
	// retention it keeps none of them: the run's metadata only.
	DescribeTable("a workflow run",
		func(level string, kept bool) {
			if code, body := chatsDo(http.MethodGet, chatsBase()+"/workflows", nil); code != http.StatusOK {
				Skip("workflows are off on this server: " + string(body))
			}
			sentinel := newSentinel("FLOW")
			code, out := chatsDo(http.MethodPost, chatsBase()+"/workflows", map[string]any{
				"name": "incognito-" + strings.ToLower(sentinel[len(sentinel)-8:]),
				"steps": []map[string]any{{"id": "n", "kind": "inbox", "config_version": 1,
					"config": map[string]any{"title": "Flow {who}", "message": "{who}"}}},
				"links": []any{},
			})
			Expect(code).To(Equal(http.StatusCreated), string(out))
			var saved struct {
				Workflow struct {
					ID string `json:"id"`
				} `json:"workflow"`
			}
			Expect(json.Unmarshal(out, &saved)).To(Succeed())
			id := saved.Workflow.ID
			DeferCleanup(func() { chatsDo(http.MethodDelete, chatsBase()+"/workflows/"+id, nil) })

			run := map[string]any{"input": map[string]any{"who": sentinel}}
			if level == "" {
				code, out = chatsDo(http.MethodPost, chatsBase()+"/workflows/"+id+"/run", run)
			} else {
				code, out = incognitoDo(http.MethodPost, chatsBase()+"/workflows/"+id+"/run", run, level)
			}
			Expect(code).To(Equal(http.StatusAccepted), string(out))
			var r struct {
				ID string `json:"id"`
			}
			Expect(json.Unmarshal(out, &r)).To(Succeed())
			Eventually(func() string {
				_, body := chatsDo(http.MethodGet, chatsBase()+"/workflows/runs/"+r.ID, nil)
				var d struct {
					Run struct {
						Status string `json:"status"`
					} `json:"run"`
				}
				_ = json.Unmarshal(body, &d)
				return d.Run.Status
			}, 60*time.Second, 200*time.Millisecond).Should(BeElementOf("done", "failed", "stopped"))
			if kept {
				Expect(sentinelPlaces(sentinel, logs)).NotTo(BeEmpty(), "a normal run keeps its received data")
			} else {
				Expect(sentinelPlaces(sentinel, logs)).To(BeEmpty())
			}
		},
		Entry("keeps its data at the normal level, so the scan looks in the right places", "", true),
		Entry("keeps nothing at zero retention", privacy.NameZeroRetention, false),
	)

	// A step that waits for a person stores a request to approve and an Inbox
	// row. At zero retention neither holds the data of the run.
	DescribeTable("a workflow run that waits for approval",
		func(level string, kept bool) {
			if code, body := chatsDo(http.MethodGet, chatsBase()+"/approvals", nil); code != http.StatusOK {
				Skip("workflows are off on this server: " + string(body))
			}
			sentinel := newSentinel("ASK")
			code, out := chatsDo(http.MethodPost, chatsBase()+"/workflows", map[string]any{
				"name": "incognito-" + strings.ToLower(sentinel[len(sentinel)-8:]),
				"steps": []map[string]any{{"id": "n", "kind": "inbox", "config_version": 1,
					"config": map[string]any{"title": "Flow {who}", "message": "{who}"}, "ask": map[string]any{}}},
				"links": []any{},
			})
			Expect(code).To(Equal(http.StatusCreated), string(out))
			var saved struct {
				Workflow struct {
					ID string `json:"id"`
				} `json:"workflow"`
			}
			Expect(json.Unmarshal(out, &saved)).To(Succeed())
			id := saved.Workflow.ID
			DeferCleanup(func() { chatsDo(http.MethodDelete, chatsBase()+"/workflows/"+id, nil) })

			run := map[string]any{"input": map[string]any{"who": sentinel}}
			if level == "" {
				code, out = chatsDo(http.MethodPost, chatsBase()+"/workflows/"+id+"/run", run)
			} else {
				code, out = incognitoDo(http.MethodPost, chatsBase()+"/workflows/"+id+"/run", run, level)
			}
			Expect(code).To(Equal(http.StatusAccepted), string(out))
			var r struct {
				ID string `json:"id"`
			}
			Expect(json.Unmarshal(out, &r)).To(Succeed())
			Eventually(func() string {
				_, body := chatsDo(http.MethodGet, chatsBase()+"/approvals", nil)
				return string(body)
			}, 60*time.Second, 200*time.Millisecond).Should(ContainSubstring(r.ID))
			if kept {
				Expect(sentinelPlaces(sentinel, logs)).NotTo(BeEmpty(), "a normal request to approve keeps its inputs")
			} else {
				Expect(sentinelPlaces(sentinel, logs)).To(BeEmpty())
			}
		},
		Entry("keeps the inputs at the normal level", "", true),
		Entry("keeps none of them at zero retention", privacy.NameZeroRetention, false),
	)
})

// The records of add-on reminders hold the title and the detail of a thing,
// so a report of a zero-retention call writes none. The store sits under the
// data path, where the scan looks.
var _ = Describe("Add-on reminder records and incognito", Label("Incognito"), func() {
	DescribeTable("a report",
		func(level privacy.Level, kept bool) {
			dir := filepath.Join(localAIApp.ApplicationConfig().DataPath, "incognito-reminders")
			DeferCleanup(os.RemoveAll, dir)
			store, err := reminders.NewFileStore(filepath.Join(dir, "records.json"))
			Expect(err).ToNot(HaveOccurred())
			logs := captureLogs()
			DeferCleanup(logs.stop)
			sentinel := newSentinel("REMIND")
			_, err = (&reminders.Ingest{Store: store}).Apply(privacy.WithLevel(context.Background(), level), reminders.Report{
				Addon: "notes", Resource: "r1",
				Decl: contract.EventDeclaration{Type: "notes.note.created", Lifecycle: contract.EventCreated, Key: "id", Title: "title",
					Detail: "detail", Recipients: "people", Anchor: &contract.EventAnchor{Time: "due"}},
				Payload: fmt.Appendf(nil, `{"id":"1","title":%q,"detail":%q,"due":"2030-01-02T10:00:00Z"}`, sentinel, sentinel),
			})
			Expect(err).ToNot(HaveOccurred())
			if kept {
				Expect(sentinelPlaces(sentinel, logs)).ToNot(BeEmpty(), "a normal report is kept, so the scan looks in the right places")
			} else {
				Expect(sentinelPlaces(sentinel, logs)).To(BeEmpty())
			}
		},
		Entry("is kept at the normal level", privacy.Normal, true),
		Entry("leaves nothing at zero retention", privacy.ZeroRetention, false),
	)
})

func newSentinel(kind string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "SENTINEL-" + kind + "-" + strings.ToUpper(hex.EncodeToString(b[:]))
}

func incognitoDo(method, url string, body any, level string) (int, []byte) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		Expect(err).ToNot(HaveOccurred())
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	Expect(err).ToNot(HaveOccurred())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(privacy.Header, level)
	resp, err := http.DefaultClient.Do(req)
	Expect(err).ToNot(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	Expect(err).ToNot(HaveOccurred())
	return resp.StatusCode, out
}

func incognitoCreate(body map[string]any, level string) string {
	code, out := incognitoDo(http.MethodPost, chatsBase(), body, level)
	ExpectWithOffset(1, code).To(Equal(http.StatusCreated), string(out))
	var c struct {
		ID        string `json:"id"`
		Incognito string `json:"incognito"`
	}
	ExpectWithOffset(1, json.Unmarshal(out, &c)).To(Succeed())
	ExpectWithOffset(1, c.Incognito).To(Equal(level))
	return c.ID
}

func incognitoSend(id, text, level string) {
	code, out := incognitoDo(http.MethodPost, chatsBase()+"/"+id+"/messages", map[string]string{"text": text}, level)
	ExpectWithOffset(1, code).To(Equal(http.StatusOK), string(out))
}

func usageRequests() int64 {
	code, out := chatsDo(http.MethodGet, strings.TrimSuffix(apiURL, "/v1")+"/api/usage?period=day", nil)
	Expect(code).To(Equal(http.StatusOK), string(out))
	var r struct {
		Totals struct {
			RequestCount int64 `json:"request_count"`
		} `json:"totals"`
	}
	Expect(json.Unmarshal(out, &r)).To(Succeed())
	return r.Totals.RequestCount
}

func putHomeFile(path, text string) {
	req, err := http.NewRequest(http.MethodPut, chatsBase()+"/files/content?path="+url.QueryEscape(path), strings.NewReader(text))
	Expect(err).ToNot(HaveOccurred())
	resp, err := http.DefaultClient.Do(req)
	Expect(err).ToNot(HaveOccurred())
	_ = resp.Body.Close()
	Expect(resp.StatusCode).To(Equal(http.StatusOK))
}

// homeFilesContain searches the person's files under dir.
func homeFilesContain(dir, text string) bool {
	code, out := chatsDo(http.MethodGet, chatsBase()+"/files/search?q="+url.QueryEscape(text), nil)
	Expect(code).To(Equal(http.StatusOK), string(out))
	return strings.Contains(string(out), dir)
}

func clearTraces() {
	for _, p := range []string{"/api/traces/clear", "/api/backend-traces/clear"} {
		code, _ := chatsDo(http.MethodPost, strings.TrimSuffix(apiURL, "/v1")+p, nil)
		Expect(code).To(BeNumerically("<", 300))
	}
}

// tracesContain reads the API and backend traces the server holds.
func tracesContain(text string) bool {
	root := strings.TrimSuffix(apiURL, "/v1")
	for _, p := range []string{"/api/traces?full=true&limit=1000", "/api/backend-traces?full=true&limit=1000"} {
		code, out := chatsDo(http.MethodGet, root+p, nil)
		Expect(code).To(Equal(http.StatusOK), string(out))
		if bytes.Contains(out, []byte(text)) {
			return true
		}
	}
	return false
}

// sentinelPlaces lists every place that holds text: a file under the data
// path, the generated content or the models, a trace, or a log line.
func sentinelPlaces(text string, logs *logCapture) []string {
	var found []string
	cfg := localAIApp.ApplicationConfig()
	roots := []string{cfg.DataPath, cfg.GeneratedContentDir, modelsPath, backendTempDir}
	for _, root := range roots {
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err != nil || info.Size() > 256<<20 {
				return nil
			}
			b, err := os.ReadFile(path)
			if err == nil && bytes.Contains(b, []byte(text)) {
				found = append(found, "file "+path)
			}
			return nil
		})
	}
	if tracesContain(text) {
		found = append(found, "traces")
	}
	if line := logs.find(text); line != "" {
		found = append(found, "log: "+line)
	}
	return found
}

// logCapture holds what the server logs while a spec runs: the xlog logger
// writes to the standard output, the chats to the standard log.
type logCapture struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	r, w   *os.File
	stdout *os.File
	done   chan struct{}
}

func captureLogs() *logCapture {
	r, w, err := os.Pipe()
	Expect(err).ToNot(HaveOccurred())
	c := &logCapture{r: r, w: w, stdout: os.Stdout, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		chunk := make([]byte, 32<<10)
		for {
			n, err := r.Read(chunk)
			if n > 0 {
				c.mu.Lock()
				c.buf.Write(chunk[:n])
				c.mu.Unlock()
				_, _ = c.stdout.Write(chunk[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	os.Stdout = w
	xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("debug"), "text"))
	log.SetOutput(w)
	return c
}

func (c *logCapture) stop() {
	os.Stdout = c.stdout
	xlog.SetLogger(xlog.NewLogger(xlog.LogLevel(os.Getenv(xlog.EnvLogLevel)), os.Getenv(xlog.EnvLogFormat)))
	log.SetOutput(os.Stderr)
	_ = c.w.Close()
	<-c.done
	_ = c.r.Close()
}

// find returns the first captured line that holds text.
func (c *logCapture) find(text string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, line := range strings.Split(c.buf.String(), "\n") {
		if strings.Contains(line, text) {
			return fmt.Sprintf("%.300s", line)
		}
	}
	return ""
}
