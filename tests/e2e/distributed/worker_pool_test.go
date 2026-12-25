//go:build linux

package distributed_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A single-machine LocalAI that accepts workers (--accept-workers), with real
// processes and nothing else: no PostgreSQL, no NATS, no accounts. The
// frontend keeps its registry in a SQLite file, and a worker on the same
// machine joins with a join token and answers a chat through its tunnel.
//
// It runs with `make test-e2e-worker-pool` and needs no docker. It needs a Go
// toolchain, or LOCALAI_E2E_BIN and LOCALAI_E2E_MOCK_BACKEND (see
// process_harness_test.go).
var _ = Describe("A single-machine instance that accepts workers, with real processes", Ordered, Label("WorkerPool"), func() {
	var (
		stack  *procStack
		fe     *stackFrontend
		feDir  string
		wkDir  string
		token  string
		nodeID string
		// proxy is a reverse proxy on the same host: the frontend sees a
		// loopback peer for every client of the proxy.
		proxy string
	)

	const (
		settle     = 120 * time.Second
		poll       = 500 * time.Millisecond
		name       = "pool-worker"
		localModel = "pool-local"
		farModel   = "pool-remote"
	)

	type reply struct {
		code int
		body string
	}
	// call sends a request to the frontend with no credential. header pairs
	// are "Name: value"; "Host: x" sets the host of the request.
	call := func(method, target, body string, header ...string) reply {
		GinkgoHelper()
		req, err := http.NewRequest(method, target, strings.NewReader(body))
		Expect(err).ToNot(HaveOccurred())
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, h := range header {
			k, v, _ := strings.Cut(h, ": ")
			if strings.EqualFold(k, "Host") {
				req.Host = v
				continue
			}
			req.Header.Set(k, v)
		}
		resp, err := stack.httpClient.Do(req)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return reply{resp.StatusCode, string(b)}
	}
	mint := func(target string, header ...string) reply {
		GinkgoHelper()
		return call(http.MethodPost, target+"/api/cluster/join-tokens", `{"routes":["websocket"],"label":"`+name+`"}`, header...)
	}
	type nodeRow struct {
		ID            string    `json:"id"`
		Name          string    `json:"name"`
		Status        string    `json:"status"`
		Attached      string    `json:"attached"`
		LastHeartbeat time.Time `json:"last_heartbeat"`
	}
	nodes := func() []nodeRow {
		GinkgoHelper()
		r := call(http.MethodGet, fe.url()+"/api/nodes", "")
		Expect(r.code).To(Equal(http.StatusOK), r.body)
		var all []nodeRow
		Expect(json.Unmarshal([]byte(r.body), &all)).To(Succeed())
		return all
	}
	chat := func(model string) reply {
		GinkgoHelper()
		return call(http.MethodPost, fe.url()+"/v1/chat/completions",
			`{"model":"`+model+`","messages":[{"role":"user","content":"hello"}]}`)
	}
	writeModel := func(model string) {
		GinkgoHelper()
		cfg := "name: " + model + "\nbackend: mock\ncontext_size: 4096\nparameters:\n  model: " + model + ".bin\n"
		Expect(os.WriteFile(filepath.Join(feDir, "models", model+".yaml"), []byte(cfg), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(feDir, "models", model+".bin"), []byte("weights of "+model), 0o644)).To(Succeed())
	}
	mockBackend := func(dir string) {
		GinkgoHelper()
		backend := filepath.Join(dir, "backends", "mock")
		Expect(os.MkdirAll(backend, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(backend, "run.sh"), []byte(fmt.Sprintf("#!/bin/sh\nexec %s \"$@\"\n", stack.mock)), 0o755)).To(Succeed())
	}

	BeforeAll(func() {
		stack = &procStack{root: GinkgoT().TempDir(), httpClient: &http.Client{Timeout: 120 * time.Second}}
		var skip string
		stack.localAI, stack.mock, skip = stackBinaries(stack.root)
		if skip != "" {
			Skip(skip)
		}
		DeferCleanup(stack.stopAll)
		// Runs before stopAll: a process that gets SIGTERM stops its backends.
		// A backend runs in its own process group, so the group kill of
		// stopAll would leave it running.
		DeferCleanup(func() {
			for i := len(stack.procs) - 1; i >= 0; i-- {
				p := stack.procs[i]
				if !p.alive() {
					continue
				}
				_ = syscall.Kill(p.pid(), syscall.SIGTERM)
				select {
				case <-p.done:
				case <-time.After(20 * time.Second):
				}
			}
		})

		port := freePort()
		feDir = filepath.Join(stack.root, "pool-frontend")
		for _, d := range []string{"models", "backends", "cfg", "gen", "up", "data"} {
			Expect(os.MkdirAll(filepath.Join(feDir, d), 0o755)).To(Succeed())
		}
		// This machine can run the model too: it serves while no worker can.
		mockBackend(feDir)
		writeModel(localModel)

		fe = &stackFrontend{port: port, dir: feDir}
		// No database URL, no NATS URL, no authentication, no API key and no
		// registration token: the pool makes its own secret.
		fe.env = []string{
			"LOCALAI_ACCEPT_WORKERS=true",
			"LOCALAI_DISTRIBUTED_DISK_HEADROOM_CHECK=false",
		}
		fe.args = []string{"run",
			"--address", fmt.Sprintf("127.0.0.1:%d", port),
			"--models-path", filepath.Join(feDir, "models"),
			"--data-path", filepath.Join(feDir, "data"),
			"--backends-path", filepath.Join(feDir, "backends"),
			"--backends-system-path", filepath.Join(feDir, "nosys"),
			"--localai-config-dir", filepath.Join(feDir, "cfg"),
			"--generated-content-path", filepath.Join(feDir, "gen"),
			"--upload-path", filepath.Join(feDir, "up"),
			"--log-level", "debug",
			"--addons-enabled=false",
		}
		fe.stackProc = stack.start("pool-frontend", feDir, fe.env, fe.args...)
		Eventually(func() int {
			resp, err := stack.httpClient.Get(fe.url() + "/readyz")
			if err != nil {
				return 0
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}, settle, poll).Should(Equal(http.StatusOK), "the frontend did not come up")

		wkDir = filepath.Join(stack.root, name)
		Expect(os.MkdirAll(filepath.Join(wkDir, "models"), 0o755)).To(Succeed())
		mockBackend(wkDir)

		target, err := url.Parse(fe.url())
		Expect(err).ToNot(HaveOccurred())
		proxyPort := freePort()
		srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", proxyPort), Handler: httputil.NewSingleHostReverseProxy(target)}
		go func() { _ = srv.ListenAndServe() }()
		DeferCleanup(func() { _ = srv.Close() })
		proxy = fmt.Sprintf("http://127.0.0.1:%d", proxyPort)
		Eventually(func() int {
			resp, err := stack.httpClient.Get(proxy + "/readyz")
			if err != nil {
				return 0
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}, settle, poll).Should(Equal(http.StatusOK), "the proxy did not come up")
	})

	JustAfterEach(func() {
		if CurrentSpecReport().Failed() && stack != nil {
			stack.dumpLogs()
		}
	})

	It("keeps its registry in SQLite and its secret in a file of the owner", func() {
		Expect(filepath.Join(feDir, "data", "workers.db")).To(BeAnExistingFile())
		info, err := os.Stat(filepath.Join(feDir, "data", "worker-pool-secret"))
		Expect(err).ToNot(HaveOccurred())
		probe := filepath.Join(feDir, "mode-probe")
		Expect(os.WriteFile(probe, nil, 0o600)).To(Succeed())
		if pi, err := os.Stat(probe); err == nil && pi.Mode().Perm() == 0o600 {
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		}
		Expect(nodes()).To(BeEmpty())
	})

	It("serves a model on this machine while it has no worker", func() {
		Eventually(func() int { return chat(localModel).code }, settle, poll).Should(Equal(http.StatusOK))
		Expect(nodes()).To(BeEmpty())
	})

	It("refuses a worker that shows no secret", func() {
		Expect(call(http.MethodPost, fe.url()+"/api/node/register", `{"name":"intruder","address":"127.0.0.1:1"}`).code).
			To(Equal(http.StatusUnauthorized))
		Expect(call(http.MethodPost, fe.url()+"/api/node/register", `{"name":"intruder","join_token":"ljt_0000000000000000.nope"}`).code).
			To(Equal(http.StatusUnauthorized))
		Expect(call(http.MethodPost, fe.url()+"/api/node/register", `{"name":"intruder"}`, "Authorization: Bearer guess").code).
			To(Equal(http.StatusUnauthorized))
		Expect(nodes()).To(BeEmpty())
	})

	It("refuses to make a join token for a request that a proxy on this machine forwards", func() {
		r := mint(proxy)
		Expect(r.code).To(Equal(http.StatusForbidden), r.body)
		Expect(r.body).To(ContainSubstring("only on the machine that runs LocalAI"))
		Expect(r.body).ToNot(ContainSubstring("ljt_"))
	})

	It("refuses to make a join token for a browser on another site and for a rebound name", func() {
		for _, h := range [][]string{
			{"X-Forwarded-For: 203.0.113.9"},
			{"Forwarded: for=203.0.113.9"},
			{"X-Real-IP: 203.0.113.9"},
			{"Host: evil.example"},
			{"Origin: http://evil.example", "Sec-Fetch-Site: cross-site"},
			{"Origin: http://evil.example"},
			{"Sec-Fetch-Site: same-site"},
		} {
			r := mint(fe.url(), h...)
			Expect(r.code).To(BeNumerically(">=", 400), "%v: %s", h, r.body)
			Expect(r.code).To(BeNumerically("<", 500), "%v: %s", h, r.body)
			Expect(r.body).ToNot(ContainSubstring("ljt_"), "%v", h)
		}
		r := call(http.MethodGet, fe.url()+"/api/cluster/join-tokens", "")
		Expect(r.code).To(Equal(http.StatusOK))
		Expect(strings.TrimSpace(r.body)).To(Equal("[]"), "a refused request made a token")
	})

	It("makes a join token for the operator on this machine", func() {
		r := mint(fe.url())
		Expect(r.code).To(Equal(http.StatusCreated), r.body)
		var minted struct {
			Token string `json:"token"`
		}
		Expect(json.Unmarshal([]byte(r.body), &minted)).To(Succeed())
		Expect(minted.Token).To(HavePrefix("ljt_"))
		token = minted.Token
	})

	It("holds the worker that joins until the operator on this machine approves it", func() {
		// servePort is the base port of the worker that runs now. Its file
		// server listens one port below.
		var servePort int
		listens := func() bool {
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", servePort-1), time.Second)
			if err != nil {
				return false
			}
			_ = conn.Close()
			return true
		}
		startWorker := func() *stackProc {
			GinkgoHelper()
			servePort = workerBasePort()
			return stack.start(name, wkDir, []string{"LOCALAI_HEARTBEAT_INTERVAL=3s"}, "worker",
				"--register-to", fe.url(),
				"--routes", "websocket",
				"--join-token", token,
				"--backends-path", filepath.Join(wkDir, "backends"),
				"--backends-system-path", filepath.Join(wkDir, "nosys"),
				"--models-path", filepath.Join(wkDir, "models"),
				"--node-name", name,
				"--serve-addr", fmt.Sprintf("127.0.0.1:%d", servePort),
				"--log-level", "debug",
			)
		}
		worker := func() nodeRow {
			GinkgoHelper()
			for _, n := range nodes() {
				if n.Name == name {
					return n
				}
			}
			return nodeRow{}
		}
		wk := startWorker()
		Eventually(func() string {
			n := worker()
			nodeID = n.ID
			return n.Status
		}, settle, poll).Should(Equal("pending"))
		// A worker that waits takes no load: this machine still serves.
		Expect(chat(localModel).code).To(Equal(http.StatusOK))
		// It was not given the token of the data plane, so it serves nothing:
		// its file server does not listen.
		Consistently(listens, 3*time.Second, poll).Should(BeFalse(), "a worker that waits for approval listens")

		// The worker keeps waiting when it stops and starts again: the
		// approval is a record of its own, and a restart writes none. The
		// worker is stopped, and its node is deregistered with its own
		// credential, which is the last call of a worker that shuts down.
		Expect(syscall.Kill(wk.pid(), syscall.SIGTERM)).To(Succeed())
		Eventually(wk.done, 60*time.Second).Should(BeClosed(), "the worker did not stop")
		raw, err := os.ReadFile(filepath.Join(wkDir, "data", "node-credential.json"))
		Expect(err).ToNot(HaveOccurred())
		var own struct {
			NodeToken string `json:"node_token"`
		}
		Expect(json.Unmarshal(raw, &own)).To(Succeed())
		Expect(own.NodeToken).ToNot(BeEmpty())
		gone := call(http.MethodPost, fe.url()+"/api/node/"+nodeID+"/deregister", "", "Authorization: Bearer "+own.NodeToken)
		Expect(gone.code).To(Equal(http.StatusOK), gone.body)
		Expect(worker().Status).To(Equal("pending"))
		stopped := time.Now()
		startWorker()
		Eventually(func() time.Time { return worker().LastHeartbeat }, settle, poll).
			Should(BeTemporally(">", stopped), "the worker did not register again")
		Consistently(func() string {
			n := worker()
			return n.ID + "/" + n.Status + "/" + n.Attached
		}, 10*time.Second, poll).Should(Equal(nodeID+"/pending/"), "a restart of the worker changed its approval")
		Expect(listens()).To(BeFalse(), "a worker that waits for approval listens")
		Expect(chat(localModel).code).To(Equal(http.StatusOK))

		// The approval is bound to this machine, as the join token is: not
		// through a proxy, not for a forwarded request, a rebound name or a
		// page of another site.
		approve := "/api/nodes/" + nodeID + "/approve"
		r := call(http.MethodPost, proxy+approve, "")
		Expect(r.code).To(Equal(http.StatusForbidden), r.body)
		Expect(r.body).To(ContainSubstring("only on the machine that runs LocalAI"))
		for _, h := range [][]string{
			{"X-Forwarded-For: 127.0.0.1"},
			{"Host: evil.example"},
			{"Origin: http://evil.example", "Sec-Fetch-Site: cross-site"},
		} {
			r := call(http.MethodPost, fe.url()+approve, "", h...)
			Expect(r.code).To(BeNumerically(">=", 400), "%v: %s", h, r.body)
			Expect(r.code).To(BeNumerically("<", 500), "%v: %s", h, r.body)
		}
		for _, n := range nodes() {
			if n.Name == name {
				Expect(n.Status).To(Equal("pending"), "a refused request approved the worker")
			}
		}

		Expect(call(http.MethodPost, fe.url()+approve, "").code).To(Equal(http.StatusOK))
		Eventually(func() string {
			for _, n := range nodes() {
				if n.Name == name {
					return n.Status + "/" + n.Attached
				}
			}
			return ""
		}, settle, poll).Should(Equal("healthy/tunnel"))
		// The same worker process got the token after the approval, with no
		// restart, and serves.
		Expect(listens()).To(BeTrue())
	})

	It("serves a chat on the worker, with the model file sent through the tunnel", func() {
		writeModel(farModel)
		Eventually(func() int { return chat(farModel).code }, settle, poll).Should(Equal(http.StatusOK))

		r := call(http.MethodGet, fe.url()+"/api/nodes/"+nodeID+"/models", "")
		Expect(r.code).To(Equal(http.StatusOK), r.body)
		Expect(r.body).To(ContainSubstring(`"model_name":"` + farModel + `"`))
		Expect(r.body).To(ContainSubstring(`"state":"loaded"`))
		// The worker had no copy of the model: the frontend sent it.
		staged, err := filepath.Glob(filepath.Join(wkDir, "models", "*", farModel+".bin"))
		Expect(err).ToNot(HaveOccurred())
		Expect(staged).To(HaveLen(1))
		got, err := os.ReadFile(staged[0])
		Expect(err).ToNot(HaveOccurred())
		Expect(string(got)).To(Equal("weights of " + farModel))
	})

	It("spent the token, so a second machine cannot join with it", func() {
		Expect(call(http.MethodPost, fe.url()+"/api/node/register", `{"name":"intruder","join_token":"`+token+`"}`).code).
			To(Equal(http.StatusUnauthorized))
		for _, n := range nodes() {
			Expect(n.Name).ToNot(Equal("intruder"))
		}
	})
})
