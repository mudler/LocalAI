//go:build linux

package distributed_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Two single-machine LocalAI instances, with real processes. B joins A as a
// worker through a share link that A makes: no `local-ai worker` command. B
// runs the worker inside its own process, keeps serving its own users, and
// serves a model of A on its own backends.
//
// It runs with `make test-e2e-worker-pool` (label WorkerPool) and needs no
// docker.
var _ = Describe("An instance that joins another one with a share link", Ordered, Label("WorkerPool", "InstanceJoin"), func() {
	var (
		stack      *procStack
		a, b       *stackFrontend
		bProc      *stackProc
		link       string
		aInstance  string
		nodeID     string
		joinedRoot string
	)

	const (
		settle    = 120 * time.Second
		poll      = 500 * time.Millisecond
		nodeName  = "machine-b"
		farModel  = "join-far"
		bOwnModel = "join-b-own"
	)

	type reply struct {
		code int
		body string
	}
	call := func(method, target, body string) reply {
		GinkgoHelper()
		req, err := http.NewRequest(method, target, strings.NewReader(body))
		Expect(err).ToNot(HaveOccurred())
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := stack.httpClient.Do(req)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return reply{resp.StatusCode, string(raw)}
	}
	type nodeRow struct {
		ID     string            `json:"id"`
		Name   string            `json:"name"`
		Status string            `json:"status"`
		Labels map[string]string `json:"labels"`
	}
	nodeOnA := func() nodeRow {
		GinkgoHelper()
		r := call(http.MethodGet, a.url()+"/api/nodes", "")
		Expect(r.code).To(Equal(http.StatusOK), r.body)
		var all []nodeRow
		Expect(json.Unmarshal([]byte(r.body), &all)).To(Succeed())
		for _, n := range all {
			if n.Name == nodeName {
				return n
			}
		}
		return nodeRow{}
	}
	joinState := func() string {
		r := call(http.MethodGet, b.url()+"/api/instance-join", "")
		var st struct {
			State     string `json:"state"`
			LastError string `json:"last_error"`
		}
		_ = json.Unmarshal([]byte(r.body), &st)
		return st.State
	}
	chat := func(fe *stackFrontend, model string) reply {
		GinkgoHelper()
		return call(http.MethodPost, fe.url()+"/v1/chat/completions",
			`{"model":"`+model+`","messages":[{"role":"user","content":"hello"}]}`)
	}
	writeModel := func(dir, model string) {
		GinkgoHelper()
		cfg := "name: " + model + "\nbackend: mock\ncontext_size: 4096\nparameters:\n  model: " + model + ".bin\n"
		Expect(os.WriteFile(filepath.Join(dir, "models", model+".yaml"), []byte(cfg), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "models", model+".bin"), []byte("weights of "+model), 0o644)).To(Succeed())
	}
	mockBackend := func(dir string) {
		GinkgoHelper()
		backend := filepath.Join(dir, "backends", "mock")
		Expect(os.MkdirAll(backend, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(backend, "run.sh"), []byte(fmt.Sprintf("#!/bin/sh\nexec %s \"$@\"\n", stack.mock)), 0o755)).To(Succeed())
	}
	instance := func(name string) *stackFrontend {
		GinkgoHelper()
		dir := filepath.Join(stack.root, name)
		for _, d := range []string{"models", "backends", "cfg", "gen", "up", "data"} {
			Expect(os.MkdirAll(filepath.Join(dir, d), 0o755)).To(Succeed())
		}
		fe := &stackFrontend{port: freePort(), dir: dir}
		fe.env = []string{"LOCALAI_DISTRIBUTED_DISK_HEADROOM_CHECK=false", "TMPDIR=" + filepath.Join(dir, "tmp")}
		Expect(os.MkdirAll(filepath.Join(dir, "tmp"), 0o755)).To(Succeed())
		fe.args = []string{"run",
			"--address", fmt.Sprintf("127.0.0.1:%d", fe.port),
			"--models-path", filepath.Join(dir, "models"),
			"--data-path", filepath.Join(dir, "data"),
			"--backends-path", filepath.Join(dir, "backends"),
			"--backends-system-path", filepath.Join(dir, "nosys"),
			"--localai-config-dir", filepath.Join(dir, "cfg"),
			"--generated-content-path", filepath.Join(dir, "gen"),
			"--upload-path", filepath.Join(dir, "up"),
			"--log-level", "debug",
			"--addons-enabled=false",
		}
		return fe
	}
	up := func(name string, fe *stackFrontend) *stackProc {
		GinkgoHelper()
		p := stack.start(name, fe.dir, fe.env, fe.args...)
		Eventually(func() int {
			resp, err := stack.httpClient.Get(fe.url() + "/readyz")
			if err != nil {
				return 0
			}
			_ = resp.Body.Close()
			return resp.StatusCode
		}, settle, poll).Should(Equal(http.StatusOK), name+" did not come up")
		return p
	}
	stop := func(p *stackProc) {
		GinkgoHelper()
		Expect(syscall.Kill(p.pid(), syscall.SIGTERM)).To(Succeed())
		Eventually(p.done, 90*time.Second).Should(BeClosed(), p.name+" did not stop")
	}
	mintOn := func(fe *stackFrontend) string {
		GinkgoHelper()
		r := call(http.MethodPost, fe.url()+"/api/cluster/join-tokens", `{"routes":["websocket"],"auto_approve":true}`)
		Expect(r.code).To(Equal(http.StatusCreated), r.body)
		var minted struct {
			ShareLink string `json:"share_link"`
		}
		Expect(json.Unmarshal([]byte(r.body), &minted)).To(Succeed())
		Expect(minted.ShareLink).To(HavePrefix("localai://join?"))
		return minted.ShareLink
	}

	BeforeAll(func() {
		stack = &procStack{root: GinkgoT().TempDir(), httpClient: &http.Client{Timeout: 120 * time.Second}}
		var skip string
		stack.localAI, stack.mock, skip = stackBinaries(stack.root)
		if skip != "" {
			Skip(skip)
		}
		DeferCleanup(stack.stopAll)
		DeferCleanup(func() {
			for i := len(stack.procs) - 1; i >= 0; i-- {
				p := stack.procs[i]
				if !p.alive() {
					continue
				}
				_ = syscall.Kill(p.pid(), syscall.SIGTERM)
				select {
				case <-p.done:
				case <-time.After(30 * time.Second):
				}
			}
		})

		// A has the model and no backend for it: only a worker can serve it.
		a = instance("instance-a")
		writeModel(a.dir, farModel)
		up("instance-a", a)

		// B has the backend, and a model of its own.
		b = instance("instance-b")
		mockBackend(b.dir)
		writeModel(b.dir, bOwnModel)
		bProc = up("instance-b", b)
		joinedRoot = filepath.Join(b.dir, "data", "joined")
	})

	JustAfterEach(func() {
		if CurrentSpecReport().Failed() && stack != nil {
			stack.dumpLogs()
		}
	})

	It("makes a share link on A next to the commands", func() {
		link = mintOn(a)
		u, err := url.Parse(link)
		Expect(err).ToNot(HaveOccurred())
		Expect(u.Query().Get("u")).To(Equal(a.url()))
		aInstance = u.Query().Get("i")
		Expect(aInstance).ToNot(BeEmpty())
		// The list of tokens never shows it again.
		r := call(http.MethodGet, a.url()+"/api/cluster/join-tokens", "")
		Expect(r.body).ToNot(ContainSubstring("localai://"))
		Expect(r.body).ToNot(ContainSubstring(u.Query().Get("t")))
	})

	It("shows on B what B will offer, then joins with the offer the admin chose", func() {
		r := call(http.MethodPost, b.url()+"/api/instance-join/preview", `{"link":"`+link+`"}`)
		Expect(r.code).To(Equal(http.StatusOK), r.body)
		Expect(r.body).To(ContainSubstring(`"loopback":true`))
		Expect(r.body).To(ContainSubstring(`"offer":`))

		r = call(http.MethodPost, b.url()+"/api/instance-join", `{"link":"`+link+`"}`)
		Expect(r.code).To(Equal(http.StatusBadRequest), "a join with no offer chosen")

		r = call(http.MethodPost, b.url()+"/api/instance-join",
			`{"link":"`+link+`","node_name":"`+nodeName+`","offer":{"enabled":true,"max_loads":2,"memory_percent":0}}`)
		Expect(r.code).To(Equal(http.StatusAccepted), r.body)
		Expect(r.body).ToNot(ContainSubstring("ljt_"))

		Eventually(joinState, settle, poll).Should(Equal("connected"))
		Eventually(func() string { return nodeOnA().Status }, settle, poll).Should(Equal("healthy"))
		n := nodeOnA()
		nodeID = n.ID
		Expect(n.Labels).To(HaveKey("node.instance"))
	})

	It("serves a model of A on the backends of B, and B keeps serving its own users", func() {
		Eventually(func() int { return chat(a, farModel).code }, settle, poll).Should(Equal(http.StatusOK))
		r := call(http.MethodGet, a.url()+"/api/nodes/"+nodeID+"/models", "")
		Expect(r.code).To(Equal(http.StatusOK), r.body)
		Expect(r.body).To(ContainSubstring(`"model_name":"` + farModel + `"`))
		// The model file of A went to the directory of the join, not to the
		// models of B.
		staged, err := filepath.Glob(filepath.Join(joinedRoot, "models", "*", farModel+".bin"))
		Expect(err).ToNot(HaveOccurred())
		Expect(staged).To(HaveLen(1))
		Expect(filepath.Join(b.dir, "models", farModel+".yaml")).ToNot(BeAnExistingFile())

		Eventually(func() int { return chat(b, bOwnModel).code }, settle, poll).Should(Equal(http.StatusOK))
		// The model of B stays on B: A never sees it.
		r = call(http.MethodGet, a.url()+"/api/nodes/"+nodeID+"/models", "")
		Expect(r.body).ToNot(ContainSubstring(bOwnModel))
	})

	It("spent the link: it joins nothing a second time", func() {
		u, err := url.Parse(link)
		Expect(err).ToNot(HaveOccurred())
		r := call(http.MethodPost, a.url()+"/api/node/register", `{"name":"intruder","join_token":"`+u.Query().Get("t")+`"}`)
		Expect(r.code).To(Equal(http.StatusUnauthorized), r.body)
		raw, err := os.ReadFile(filepath.Join(joinedRoot, "join.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(raw)).ToNot(ContainSubstring("ljt_"), "the spent token stays on the disk of B")
	})

	It("refuses a loop in both directions", func() {
		// A link of B leads to an instance that is a worker of A.
		back := mintOn(b)
		r := call(http.MethodPost, a.url()+"/api/instance-join/preview", `{"link":"`+back+`"}`)
		Expect(r.code).To(Equal(http.StatusConflict), r.body)
		Expect(r.body).To(ContainSubstring("is a worker of this instance"))

		// B refuses a worker that says it is A, the instance B joined.
		u, err := url.Parse(back)
		Expect(err).ToNot(HaveOccurred())
		r = call(http.MethodPost, b.url()+"/api/node/register",
			`{"name":"a-as-worker","routable":false,"join_token":"`+u.Query().Get("t")+`","labels":{"node.instance":"`+aInstance+`"}}`)
		Expect(r.code).To(Equal(http.StatusConflict), r.body)
		Expect(r.body).To(ContainSubstring("this instance is a worker of the instance that asks to join it"))

		// A link to B itself.
		r = call(http.MethodPost, b.url()+"/api/instance-join/preview", `{"link":"`+back+`"}`)
		Expect(r.code).To(Equal(http.StatusConflict), r.body)
		Expect(r.body).To(ContainSubstring("this instance itself"))
	})

	It("joins again after B restarts, as the same node", func() {
		stop(bProc)
		Eventually(func() string { return nodeOnA().Status }, settle, poll).ShouldNot(Equal("healthy"))
		bProc = up("instance-b", b)
		Eventually(joinState, settle, poll).Should(Equal("connected"))
		Eventually(func() string {
			n := nodeOnA()
			return n.ID + "/" + n.Status
		}, settle, poll).Should(Equal(nodeID + "/healthy"))
		Eventually(func() int { return chat(a, farModel).code }, settle, poll).Should(Equal(http.StatusOK))
	})

	It("leaves: A drains B within one heartbeat, and B forgets the join", func() {
		left := time.Now()
		r := call(http.MethodDelete, b.url()+"/api/instance-join", "")
		Expect(r.code).To(Equal(http.StatusOK), r.body)
		Expect(r.body).To(ContainSubstring(`"state":"left"`))
		// The worker drained and deregistered before the answer; the heartbeat
		// of a worker is 10 s.
		Eventually(func() string { return nodeOnA().Status }, 10*time.Second, poll).
			Should(BeElementOf("offline", "draining"))
		Expect(time.Since(left)).To(BeNumerically("<", 40*time.Second))
		Expect(joinedRoot).ToNot(BeADirectory())
		Expect(joinState()).To(Equal("left"))
		Eventually(func() int { return chat(b, bOwnModel).code }, settle, poll).Should(Equal(http.StatusOK))
	})
})
