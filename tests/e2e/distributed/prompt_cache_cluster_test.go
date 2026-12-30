//go:build linux

package distributed_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	pgdriver "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The cluster copy of the disk prompt cache, with real processes: a frontend
// with accounts, and two workers with directories of their own. A conversation
// runs on worker A; A goes away; its next turn runs on worker B.
//
// The same specs run in two ways:
//
//   - PromptCacheCluster (make test-e2e-distributed-prompt-cache), with the mock
//     backend, which keeps a disk cache without an engine;
//   - PromptCacheClusterReal (make test-e2e-distributed-prompt-cache-real), with
//     a llama.cpp backend: LOCALAI_E2E_LLAMA_BACKEND is the directory of its
//     run.sh and LOCALAI_E2E_CACHE_MODEL a GGUF file. CPU is enough.
//
// Both need docker, or LOCALAI_E2E_PG_URL and LOCALAI_E2E_NATS_URL, which name
// servers that run already. The user of the first may create databases.
// LOCALAI_E2E_KEEP_LOGS is a directory that keeps the logs of the processes.
var (
	_ = Describe("The cluster copy of the prompt cache", Ordered, ContinueOnFailure, Label("PromptCacheCluster"), func() {
		promptCacheClusterSpecs(func(s *procStack) cacheVariant {
			weights := filepath.Join(s.root, "weights.gguf")
			Expect(os.WriteFile(weights, []byte("mock weights"), 0o600)).To(Succeed())
			return cacheVariant{
				backend:   s.mock,
				modelFile: weights, words: 1500,
				// 4 MiB take half a minute at the 1 Mbit/s of the backlog spec.
				workerEnv: []string{"MOCK_PROMPT_CACHE_STATE_BYTES=4194304"},
			}
		})
	})

	_ = Describe("The cluster copy of the prompt cache with llama.cpp", Ordered, ContinueOnFailure, Label("PromptCacheClusterReal"), func() {
		promptCacheClusterSpecs(func(*procStack) cacheVariant {
			dir, model := os.Getenv("LOCALAI_E2E_LLAMA_BACKEND"), os.Getenv("LOCALAI_E2E_CACHE_MODEL")
			if dir == "" || model == "" {
				Skip("LOCALAI_E2E_LLAMA_BACKEND and LOCALAI_E2E_CACHE_MODEL are not set")
			}
			return cacheVariant{
				backend:   filepath.Join(dir, "run.sh"),
				modelFile: model, words: 2800, chatTemplate: true,
			}
		})
	})
)

const (
	cacheModel  = "cache-model"
	cacheSettle = 3 * time.Minute
	cachePoll   = 500 * time.Millisecond
	// cacheSlack is how many tokens a restore on another node may be short of
	// a local one.
	cacheSlack = 8
)

// cacheVariant is what differs between the mock and a real backend.
type cacheVariant struct {
	backend      string // the executable that serves gRPC
	modelFile    string
	words        int // of the first message
	chatTemplate bool
	workerEnv    []string
}

// cacheTurn is one answer.
type cacheTurn struct {
	text           string
	prompt, cached int
	node           string // the id of the worker
	took           time.Duration
}

type cacheMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// cacheTalk is a conversation. Its messages are the ones of the answers, as a
// chat client sends them back.
type cacheTalk struct{ messages []cacheMessage }

func (t *cacheTalk) next(question string) []cacheMessage {
	return append(append([]cacheMessage{}, t.messages...), cacheMessage{"user", question})
}

// cacheCluster is a frontend on a database of its own, and its workers.
type cacheCluster struct {
	*procStack
	v       cacheVariant
	fe      *stackFrontend
	db      *gorm.DB
	workers map[string]*stackProc
}

func (c *cacheCluster) dir(worker string) string { return filepath.Join(c.root, worker) }

// pids is the file with the backend processes that the worker started.
func (c *cacheCluster) pids(worker string) string {
	return filepath.Join(c.dir(worker), "backend.pids")
}

// killBackends ends the backends of a worker that was killed. Each leads a
// process group of its own, so they outlive the worker.
func (c *cacheCluster) killBackends(worker string) {
	b, _ := os.ReadFile(c.pids(worker))
	for _, field := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 1 {
			continue
		}
		if group, err := syscall.Getpgid(pid); err != nil || group != pid {
			continue
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func (c *cacheCluster) stop() {
	c.stopAll()
	for name := range c.workers {
		c.killBackends(name)
	}
}

// startWorker starts a worker, or starts it again on the directories it had.
func (c *cacheCluster) startWorker(name string) {
	GinkgoHelper()
	dir := c.dir(name)
	backend := filepath.Join(dir, "backends", "llama-cpp")
	Expect(os.MkdirAll(backend, 0o755)).To(Succeed())
	Expect(os.MkdirAll(filepath.Join(dir, "models"), 0o755)).To(Succeed())
	runSh := fmt.Sprintf("#!/bin/sh\necho $$ >> %q\nexec %q \"$@\"\n", c.pids(name), c.v.backend)
	Expect(os.WriteFile(filepath.Join(backend, "run.sh"), []byte(runSh), 0o755)).To(Succeed())
	env := append([]string{
		"LOCALAI_HEARTBEAT_INTERVAL=2s",
		"LOCALAI_REGISTRATION_TOKEN=" + stackRegToken,
	}, c.v.workerEnv...)
	c.workers[name] = c.start(name, dir, env, "worker",
		"--register-to", c.fe.url(),
		"--routes", "websocket",
		"--data-path", filepath.Join(dir, "data"),
		"--backends-path", filepath.Join(dir, "backends"),
		"--backends-system-path", filepath.Join(dir, "nosys"),
		"--models-path", filepath.Join(dir, "models"),
		"--node-name", name,
		"--serve-addr", fmt.Sprintf("127.0.0.1:%d", workerBasePort()),
		"--log-level", "debug",
	)
	Eventually(func() string { return c.node(name).Status }, cacheSettle, cachePoll).Should(Equal("healthy"), name)
}

// gone waits until the frontend routes nothing to the worker any more.
func (c *cacheCluster) gone(name string) {
	GinkgoHelper()
	Eventually(c.workers[name].done, 2*time.Minute).Should(BeClosed(), name+" did not exit")
	Eventually(func() string { return c.node(name).Status }, cacheSettle, cachePoll).ShouldNot(Equal("healthy"), name)
}

func (c *cacheCluster) kill(name string) {
	GinkgoHelper()
	c.workers[name].killGroup()
	c.killBackends(name)
	c.gone(name)
}

func (c *cacheCluster) terminate(name string) {
	GinkgoHelper()
	Expect(syscall.Kill(c.workers[name].pid(), syscall.SIGTERM)).To(Succeed())
	c.gone(name)
}

type cacheNode struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (c *cacheCluster) node(name string) cacheNode {
	code, body := c.api(c.fe, http.MethodGet, "/api/nodes", nil)
	var all []cacheNode
	if code != http.StatusOK || json.Unmarshal(body, &all) != nil {
		return cacheNode{}
	}
	for _, n := range all {
		if n.Name == name {
			return n
		}
	}
	return cacheNode{}
}

type cacheNodeStatus struct {
	Node   string `json:"node"`
	Error  string `json:"error"`
	Files  int    `json:"files"`
	Status struct {
		State string `json:"state"`
	} `json:"status"`
	Cluster *struct {
		Supported    bool             `json:"supported"`
		BacklogFiles int              `json:"backlog_files"`
		BacklogBytes int64            `json:"backlog_bytes"`
		Pulls        int64            `json:"pulls"`
		Hits         int64            `json:"hits"`
		Skipped      map[string]int64 `json:"skipped"`
		LastError    string           `json:"last_error"`
	} `json:"cluster"`
}

// status is the prompt cache status of one worker, as the settings page reads
// it. ok is false while the worker does not report its cluster copy.
func (c *cacheCluster) status(name string) (st cacheNodeStatus, ok bool) {
	code, body := c.api(c.fe, http.MethodGet, "/api/prompt-cache", nil)
	var report struct {
		Nodes []cacheNodeStatus `json:"nodes"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &report) != nil {
		return st, false
	}
	for _, n := range report.Nodes {
		if n.Node == name {
			return n, n.Error == "" && n.Cluster != nil && n.Cluster.Supported
		}
	}
	return st, false
}

type cacheRow struct {
	Nsid, Name, State string
	NTokens           int
}

func (c *cacheCluster) rows() []cacheRow {
	GinkgoHelper()
	var rows []cacheRow
	Expect(c.db.Raw("SELECT nsid, name, state, n_tokens FROM prompt_cache_cluster_entries ORDER BY id").Scan(&rows).Error).To(Succeed())
	return rows
}

func (c *cacheCluster) ready() []cacheRow {
	GinkgoHelper()
	var out []cacheRow
	for _, r := range c.rows() {
		if r.State == "ready" {
			out = append(out, r)
		}
	}
	return out
}

func cacheFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(d.Name(), ".cache") {
			out = append(out, d.Name())
		}
		return nil
	})
	return out
}

func (c *cacheCluster) files(worker string) []string {
	return cacheFiles(filepath.Join(c.dir(worker), "data", "prompt-cache"))
}

func (c *cacheCluster) objects() []string {
	return cacheFiles(filepath.Join(c.root, "shared-data", "objectstore", "prompt-cache"))
}

// uploaded waits until the store holds the prompt of turn t and the worker has
// nothing left to upload.
func (c *cacheCluster) uploaded(worker string, t cacheTurn) {
	GinkgoHelper()
	Eventually(func() error {
		st, ok := c.status(worker)
		if !ok {
			return fmt.Errorf("no status of %s: %+v", worker, st)
		}
		if st.Cluster.BacklogFiles != 0 {
			return fmt.Errorf("%d entries wait, last error %q", st.Cluster.BacklogFiles, st.Cluster.LastError)
		}
		for _, r := range c.ready() {
			if r.NTokens >= t.prompt-cacheSlack {
				return nil
			}
		}
		return fmt.Errorf("the store has no entry of %d tokens: %+v", t.prompt, c.rows())
	}, cacheSettle, cachePoll).Should(Succeed())
}

// cacheUser is a person with an account and a browser session: only a session
// may ask for zero retention.
type cacheUser struct {
	c      *cacheCluster
	client *http.Client
}

func (c *cacheCluster) user(name string) *cacheUser {
	GinkgoHelper()
	jar, err := cookiejar.New(nil)
	Expect(err).ToNot(HaveOccurred())
	u := &cacheUser{c: c, client: &http.Client{Jar: jar, Timeout: 15 * time.Minute}}
	body, _ := json.Marshal(map[string]any{"email": name + "@example.com", "password": "correct horse battery " + name, "name": name})
	resp, err := u.client.Post(c.fe.url()+"/api/auth/register", "application/json", bytes.NewReader(body))
	Expect(err).ToNot(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	Expect(resp.StatusCode).To(Equal(http.StatusCreated), string(out))
	return u
}

// ask sends messages, greedy and streamed. level is the incognito marker of the
// web UI, or "".
func (u *cacheUser) ask(messages []cacheMessage, level string) cacheTurn {
	GinkgoHelper()
	body, err := json.Marshal(map[string]any{
		"model": cacheModel, "messages": messages, "stream": true, "temperature": 0, "seed": 1, "max_tokens": 64,
		"stream_options":       map[string]any{"include_usage": true},
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	})
	Expect(err).ToNot(HaveOccurred())
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, u.c.fe.url()+"/v1/chat/completions", bytes.NewReader(body))
	Expect(err).ToNot(HaveOccurred())
	req.Header.Set("Content-Type", "application/json")
	if level != "" {
		req.Header.Set("X-LocalAI-Incognito", level)
	}
	start := time.Now()
	resp, err := u.client.Do(req)
	Expect(err).ToNot(HaveOccurred())
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		Fail(fmt.Sprintf("chat: %d %s", resp.StatusCode, truncate(string(b), 600)))
	}
	Expect(resp.Header.Get("X-LocalAI-Incognito")).To(Equal(level))

	t := cacheTurn{node: resp.Header.Get("X-LocalAI-Node")}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Error   any `json:"error"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int `json:"prompt_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		Expect(json.Unmarshal([]byte(data), &chunk)).To(Succeed(), data)
		Expect(chunk.Error).To(BeNil(), data)
		if len(chunk.Choices) > 0 {
			t.text += chunk.Choices[0].Delta.Content
		}
		if chunk.Usage != nil && chunk.Usage.PromptTokens > 0 {
			t.prompt, t.cached = chunk.Usage.PromptTokens, 0
			if d := chunk.Usage.PromptTokensDetails; d != nil {
				t.cached = d.CachedTokens
			}
		}
	}
	Expect(lines.Err()).ToNot(HaveOccurred())
	t.took = time.Since(start)
	Expect(t.text).ToNot(BeEmpty())
	Expect(t.prompt).To(BeNumerically(">", 0), "the answer has no usage")
	return t
}

// say asks the next question of the conversation and keeps the answer in it.
func (u *cacheUser) say(talk *cacheTalk, question string) cacheTurn {
	GinkgoHelper()
	messages := talk.next(question)
	t := u.ask(messages, "")
	talk.messages = append(messages, cacheMessage{"assistant", t.text})
	return t
}

const (
	question2 = "Which box holds the smallest number? Answer in one sentence."
	question3 = "Now name a colour of the list. Answer in one sentence."
)

// question1 is a long first message: the prefix that is worth a cache.
func (v cacheVariant) question1() string {
	colours := []string{"red", "blue", "green", "white", "black", "amber", "grey"}
	var b strings.Builder
	b.WriteString("Here is a list of boxes.")
	for i := 0; i*6 < v.words; i++ {
		fmt.Fprintf(&b, " Box %d is %s and heavy.", i+100, colours[i*i%len(colours)])
	}
	b.WriteString(" How many colours does the list use? Answer in one sentence.")
	return b.String()
}

func note(step, format string, args ...any) {
	_, _ = fmt.Fprintf(GinkgoWriter, "%-34s %s\n", step, fmt.Sprintf(format, args...))
}

func (t cacheTurn) String() string {
	return fmt.Sprintf("prompt=%d cached=%d computed=%d took=%s text=%q", t.prompt, t.cached, t.prompt-t.cached, t.took.Round(time.Millisecond), truncate(t.text, 60))
}

func promptCacheClusterSpecs(variant func(*procStack) cacheVariant) {
	var (
		base      *procStack // the binaries and the servers, no process
		admin     *gorm.DB
		v         cacheVariant
		databases int
		c         *cacheCluster

		// The third turn on the worker that wrote the cache, after a reload of
		// the model: what a restore on another node must match.
		reference     cacheTurn
		referenceTalk cacheTalk
	)

	// cluster starts a frontend on an empty database and empty directories.
	cluster := func(env ...string) *cacheCluster {
		GinkgoHelper()
		databases++
		name := fmt.Sprintf("cachecopy_%d_%d", os.Getpid(), databases)
		Expect(admin.Exec("CREATE DATABASE " + name).Error).To(Succeed())
		pgURL, err := url.Parse(base.pgURL)
		Expect(err).ToNot(HaveOccurred())
		pgURL.Path = "/" + name

		stack := *base
		stack.procs = nil
		stack.root, stack.pgURL = GinkgoT().TempDir(), pgURL.String()
		if keep := os.Getenv("LOCALAI_E2E_KEEP_LOGS"); keep != "" {
			logs := filepath.Join(stack.root, "logs")
			DeferCleanup(func() error { return os.CopyFS(filepath.Join(keep, name), os.DirFS(logs)) })
		}
		c = &cacheCluster{procStack: &stack, v: v, workers: map[string]*stackProc{}}
		DeferCleanup(c.stop)

		models := filepath.Join(stack.root, "frontend", "models")
		Expect(os.MkdirAll(models, 0o755)).To(Succeed())
		file := filepath.Base(v.modelFile)
		if os.Link(v.modelFile, filepath.Join(models, file)) != nil {
			b, err := os.ReadFile(v.modelFile)
			Expect(err).ToNot(HaveOccurred())
			Expect(os.WriteFile(filepath.Join(models, file), b, 0o644)).To(Succeed())
		}
		cfg := "name: " + cacheModel + "\nbackend: llama-cpp\ncontext_size: 8192\nthreads: 6\nparameters:\n  model: " + file + "\n"
		if v.chatTemplate {
			cfg += "template:\n  use_tokenizer_template: true\n"
		}
		Expect(os.WriteFile(filepath.Join(models, cacheModel+".yaml"), []byte(cfg), 0o644)).To(Succeed())

		c.fe = c.frontend("frontend", freePort(), append([]string{
			"LOCALAI_PROMPT_CACHE_CLUSTER=true",
			"LOCALAI_EXPOSE_NODE_HEADER=true",
			"LOCALAI_STALE_NODE_THRESHOLD=10s",
			"LOCALAI_NODE_HEARTBEAT_CHECKPOINT=2s",
			// The free space of the machine must not pause the cache.
			"LOCALAI_PROMPT_CACHE_DISK_LOW_FREE_MIB=2",
			"LOCALAI_PROMPT_CACHE_DISK_CRITICAL_FREE_MIB=1",
		}, env...)...)
		Eventually(func() error {
			_, err := c.busOf(c.fe)
			return err
		}, cacheSettle, cachePoll).Should(Succeed(), "the frontend did not come up")
		c.db, err = gorm.Open(pgdriver.Open(c.pgURL), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if sql, err := c.db.DB(); err == nil {
				_ = sql.Close()
			}
		})
		c.user("admin") // the first account is the administrator
		c.startWorker("worker-a")
		return c
	}

	// twoTurns runs the start of the conversation on worker A.
	twoTurns := func(u *cacheUser) (talk *cacheTalk, second cacheTurn) {
		GinkgoHelper()
		a := c.node("worker-a").ID
		talk = &cacheTalk{}
		first := u.say(talk, v.question1())
		Expect(first.node).To(Equal(a))
		Expect(first.cached).To(BeZero())
		second = u.say(talk, question2)
		Expect(second.node).To(Equal(a))
		note("  turn 1 on A", "%s", first)
		note("  turn 2 on A", "%s", second)
		return talk, second
	}

	// restores runs turn 3 on worker B and compares it with the reference.
	restores := func(u *cacheUser, talk *cacheTalk, step string) {
		GinkgoHelper()
		Expect(talk.messages).To(Equal(referenceTalk.messages), "the conversation differs from the one of the reference")
		third := u.ask(talk.next(question3), "")
		note(step, "%s", third)
		Expect(third.node).To(Equal(c.node("worker-b").ID))
		Expect(third.prompt).To(Equal(reference.prompt))
		Expect(third.cached).To(BeNumerically(">=", reference.cached-cacheSlack))
		Expect(third.text).To(Equal(reference.text), "the greedy answer differs from the one after a local restore")
	}

	BeforeAll(func() {
		base = &procStack{root: GinkgoT().TempDir(), httpClient: &http.Client{Timeout: 60 * time.Second}}
		base.pgURL, base.natsURL = os.Getenv("LOCALAI_E2E_PG_URL"), os.Getenv("LOCALAI_E2E_NATS_URL")
		external := base.pgURL != "" && base.natsURL != ""
		if _, err := exec.LookPath("docker"); err != nil && !external {
			Skip("docker is not installed, and LOCALAI_E2E_PG_URL and LOCALAI_E2E_NATS_URL are not set")
		}
		var skip string
		base.localAI, base.mock, skip = stackBinaries(base.root)
		if skip != "" {
			Skip(skip)
		}
		v = variant(base)
		if !external {
			ctx := context.Background()
			pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
				tcpostgres.WithDatabase("cachecopy"), tcpostgres.WithUsername("test"), tcpostgres.WithPassword("test"),
				testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
					WithOccurrence(2).WithStartupTimeout(60*time.Second)))
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = pg.Terminate(context.Background()) })
			base.pgURL, err = pg.ConnectionString(ctx, "sslmode=disable")
			Expect(err).ToNot(HaveOccurred())
			nc, err := tcnats.Run(ctx, "nats:2-alpine")
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = nc.Terminate(context.Background()) })
			base.natsURL, err = nc.ConnectionString(ctx)
			Expect(err).ToNot(HaveOccurred())
		}
		var err error
		admin, err = gorm.Open(pgdriver.Open(base.pgURL), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if sql, err := admin.DB(); err == nil {
				_ = sql.Close()
			}
		})
	})

	JustAfterEach(func() {
		if CurrentSpecReport().Failed() && c != nil {
			c.dumpLogs()
		}
	})

	It("restores the conversation on the same worker after a reload, as the reference", func() {
		cluster()
		u := c.user("ada")
		talk, second := twoTurns(u)
		referenceTalk = *talk
		code, body := c.api(c.fe, http.MethodPost, "/backend/shutdown", map[string]any{"model": cacheModel})
		Expect(code).To(Equal(http.StatusOK), string(body))
		reference = u.ask(talk.next(question3), "")
		note("reference: turn 3 on A, reloaded", "%s", reference)
		// Without a warm start the later specs would compare nothing.
		Expect(reference.cached).To(BeNumerically(">=", second.prompt*3/4))
	})

	It("restores it on another worker after the first one was killed", func() {
		cluster()
		u := c.user("ada")
		talk, second := twoTurns(u)
		c.uploaded("worker-a", second)
		c.kill("worker-a")
		c.startWorker("worker-b")
		restores(u, talk, "killed: turn 3 on B")
		Eventually(func() int64 {
			st, ok := c.status("worker-b")
			if !ok {
				return 0
			}
			return st.Cluster.Hits
		}, 2*time.Minute, cachePoll).Should(BeNumerically(">=", 1), "the status counts the use of the pulled entry")

		// The entries of a user are of no use to another one, and stay out of
		// the reach of their requests.
		namespaces := map[string]bool{}
		for _, r := range c.rows() {
			namespaces[r.Nsid] = true
		}
		Expect(namespaces).To(HaveLen(1))
		pulls, _ := c.status("worker-b")
		other := c.user("grace").ask(talk.next(question3), "")
		note("other user: turn 3 on B", "%s", other)
		Expect(other.cached).To(BeZero())
		after, ok := c.status("worker-b")
		Expect(ok).To(BeTrue())
		Expect(after.Cluster.Pulls).To(Equal(pulls.Cluster.Pulls), "nothing was fetched for the other user")
	})

	It("restores it on another worker after a planned shutdown directly after the turn", func() {
		cluster()
		u := c.user("ada")
		talk, _ := twoTurns(u)
		start := time.Now()
		c.terminate("worker-a")
		note("shutdown of A", "gone after %s, %d entries in the store", time.Since(start).Round(time.Millisecond), len(c.ready()))
		c.startWorker("worker-b")
		restores(u, talk, "shutdown: turn 3 on B")
	})

	It("keeps a purge that ran while the worker was away", func() {
		cluster()
		u := c.user("ada")
		talk, second := twoTurns(u)
		c.uploaded("worker-a", second)
		c.kill("worker-a")
		Expect(c.files("worker-a")).ToNot(BeEmpty())
		Expect(c.objects()).ToNot(BeEmpty())

		code, body := c.api(c.fe, http.MethodPost, "/api/prompt-cache/clear", nil)
		Expect(code).To(Equal(http.StatusOK), string(body))
		Eventually(c.objects, time.Minute, cachePoll).Should(BeEmpty())
		Expect(c.ready()).To(BeEmpty())
		Expect(c.files("worker-a")).ToNot(BeEmpty(), "the worker is away, so its files are still there")

		c.startWorker("worker-a")
		Eventually(func() []string { return c.files("worker-a") }, cacheSettle, cachePoll).Should(BeEmpty())
		Consistently(func() int { return len(c.ready()) + len(c.objects()) + len(c.files("worker-a")) }, 90*time.Second, time.Second).Should(BeZero())
		third := u.ask(talk.next(question3), "")
		note("purged: turn 3 on A", "%s", third)
		Expect(third.node).To(Equal(c.node("worker-a").ID))
		Expect(third.cached).To(BeZero())
	})

	It("takes entries of a user only from a worker that serves the user", func() {
		cluster()
		u := c.user("ada")
		_, second := twoTurns(u)
		c.uploaded("worker-a", second)
		type route struct{ NodeID, Nsid string }
		var routes []route
		Expect(c.db.Raw("SELECT node_id, nsid FROM prompt_cache_cluster_routes").Scan(&routes).Error).To(Succeed())
		Expect(routes).To(ConsistOf(route{c.node("worker-a").ID, c.ready()[0].Nsid}))

		By("giving the entries to a worker that got no request of the user")
		held := filepath.Join(c.root, "held") // renamed into place, so the worker sees only whole files
		Expect(os.CopyFS(held, os.DirFS(filepath.Join(c.dir("worker-a"), "data", "prompt-cache")))).To(Succeed())
		c.kill("worker-a")
		Expect(c.db.Exec("DELETE FROM prompt_cache_cluster_entries").Error).To(Succeed())
		c.startWorker("worker-b")
		// Before it has the settings of the cluster, a worker on a full disk
		// deletes what it holds.
		Eventually(func() string { st, _ := c.status("worker-b"); return st.Status.State }, cacheSettle, cachePoll).Should(Equal("on"))
		cache := filepath.Join(c.dir("worker-b"), "data", "prompt-cache")
		backends, err := os.ReadDir(held)
		Expect(err).ToNot(HaveOccurred())
		Expect(os.MkdirAll(cache, 0o700)).To(Succeed())
		for _, d := range backends {
			if d.IsDir() {
				Expect(os.Rename(filepath.Join(held, d.Name()), filepath.Join(cache, d.Name()))).To(Succeed())
			}
		}
		Expect(c.files("worker-b")).ToNot(BeEmpty())
		Consistently(func() int { return len(c.rows()) }, 60*time.Second, time.Second).Should(BeZero())

		By("sending it a request of the user")
		Expect(u.ask([]cacheMessage{{"user", v.question1()}}, "").node).To(Equal(c.node("worker-b").ID))
		Eventually(c.ready, cacheSettle, cachePoll).ShouldNot(BeEmpty())
	})

	It("keeps nothing of a zero-retention request, and fetches nothing for one", func() {
		const level = "zero-retention"
		sentinel := "SENTINEL-CLUSTER-COPY"
		cluster()
		u := c.user("ada")
		secret := []cacheMessage{{"user", sentinel + " " + v.question1()}}
		zero := u.ask(secret, level)
		note("zero retention on A", "%s", zero)
		// An unload writes what the backend still holds in memory.
		code, body := c.api(c.fe, http.MethodPost, "/backend/shutdown", map[string]any{"model": cacheModel})
		Expect(code).To(Equal(http.StatusOK), string(body))
		Consistently(func() int { return len(c.files("worker-a")) + len(c.rows()) + len(c.objects()) }, 20*time.Second, time.Second).Should(BeZero())

		// The same user has entries in the store: they are not for a request
		// that may leave no trace.
		talk, second := twoTurns(u)
		c.uploaded("worker-a", second)
		rows, objects := c.rows(), c.objects()
		c.kill("worker-a")
		c.startWorker("worker-b")
		third := u.ask(talk.next(question3+" "+sentinel), level)
		note("zero retention on B", "%s", third)
		Expect(third.node).To(Equal(c.node("worker-b").ID))
		Expect(third.cached).To(BeZero())
		code, body = c.api(c.fe, http.MethodPost, "/backend/shutdown", map[string]any{"model": cacheModel})
		Expect(code).To(Equal(http.StatusOK), string(body))
		Consistently(func(g Gomega) {
			g.Expect(c.files("worker-b")).To(BeEmpty())
			g.Expect(c.rows()).To(Equal(rows))
			g.Expect(c.objects()).To(Equal(objects))
		}, 20*time.Second, time.Second).Should(Succeed())
		st, ok := c.status("worker-b")
		Expect(ok).To(BeTrue())
		Expect(st.Cluster.Pulls).To(BeZero())
		for _, dir := range []string{
			filepath.Join(c.dir("worker-a"), "data", "prompt-cache"), filepath.Join(c.dir("worker-b"), "data", "prompt-cache"),
			filepath.Join(c.root, "shared-data", "objectstore"),
		} {
			Expect(filesWith(dir, sentinel)).To(BeEmpty())
		}

		// The normal request that follows does use them.
		restores(u, talk, "then a normal turn 3 on B")
	})

	It("does not hold up a request for an entry that was not uploaded yet", func() {
		cluster("LOCALAI_PROMPT_CACHE_CLUSTER_UPLOAD_MBPS=1")
		u := c.user("ada")
		talk, _ := twoTurns(u)
		var backlog int64
		Eventually(func() int64 {
			if st, ok := c.status("worker-a"); ok {
				backlog = max(backlog, st.Cluster.BacklogBytes)
			}
			return backlog
		}, time.Minute, 100*time.Millisecond).Should(BeNumerically(">", 0))
		c.kill("worker-a")
		Expect(c.ready()).To(BeEmpty())
		c.startWorker("worker-b")
		// The first request loads the model; the second one is only the wait.
		warm := u.ask([]cacheMessage{{"user", "Say hello."}}, "")
		third := u.ask(talk.next(question3), "")
		note("backlog", "%d bytes were not uploaded; a short request took %s", backlog, warm.took.Round(time.Millisecond))
		note("backlog: turn 3 on B", "%s", third)
		Expect(third.node).To(Equal(c.node("worker-b").ID))
		// A real backend reuses the start of the chat template that the warm
		// request left, so the count is not zero. The entry never arrived.
		Expect(third.cached).To(BeNumerically("<", third.prompt/2))
	})
}

// filesWith lists the files under dir that hold text.
func filesWith(dir, text string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(text)) {
			out = append(out, path)
		}
		return nil
	})
	return out
}
