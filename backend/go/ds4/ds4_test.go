//go:build !windows

package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

var _ = BeforeSuite(func() {
	self, err := os.Executable()
	Expect(err).ToNot(HaveOccurred())
	// The test binary also plays ds4-server and the ds4 tool.
	serverProgram, cliProgram = self, self
})

// modelFile writes a stand-in GGUF in a new model directory.
func modelFile(name string) string {
	p := filepath.Join(GinkgoT().TempDir(), name)
	Expect(os.WriteFile(p, []byte("GGUF"), 0o600)).To(Succeed())
	return p
}

// stubOptions loads a model with the test binary as ds4-server in mode.
func stubOptions(mode string, env map[string]string, options ...string) *pb.ModelOptions {
	e := map[string]string{"DS4_STUB_MODE": mode}
	for k, v := range env {
		e[k] = v
	}
	return &pb.ModelOptions{
		ModelFile: modelFile("ds4flash.gguf"),
		Options:   append([]string{"start_timeout:20", "stop_timeout:5"}, options...),
		EnvVars:   e,
	}
}

// pidGone reports whether pid has exited. An orphan that has exited stays a
// zombie until its new parent reaps it, which a container's init may never
// do, so a zombie counts as gone (Linux; elsewhere only a reaped pid does).
func pidGone(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(stat)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && strings.HasPrefix(strings.TrimSpace(s[i+1:]), "Z")
}

// loggedPids reads the pids a stub wrote with the given prefix ("pid",
// "engine").
func loggedPids(log, prefix string) []int {
	b, _ := os.ReadFile(log)
	var pids []int
	for _, l := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(l, prefix+" "); ok {
			n, err := strconv.Atoi(rest)
			Expect(err).ToNot(HaveOccurred())
			pids = append(pids, n)
		}
	}
	return pids
}

var _ = Describe("ds4-server command line", func() {
	argv := func(o *pb.ModelOptions) []string {
		c, err := parseLoad(o)
		Expect(err).ToNot(HaveOccurred())
		return c.argv(8080)
	}

	It("starts the ds4 gallery models with their options on loopback only", func() {
		model := modelFile("ds4flash.gguf")
		dir := filepath.Dir(model)

		Expect(argv(&pb.ModelOptions{ModelFile: model})).To(Equal([]string{
			"--model", model, "--tokens", "256", "--host", "127.0.0.1", "--port", "8080",
		}))
		Expect(argv(&pb.ModelOptions{ModelFile: model, ContextSize: 32768, Threads: 8, Options: []string{"ssd_streaming"}})).To(Equal([]string{
			"--model", model, "--ctx", "32768", "--threads", "8", "--tokens", "256", "--host", "127.0.0.1", "--port", "8080",
			"--ssd-streaming",
		}))
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"mtp_path:ds4flash-mtp.gguf", "mtp_draft:2"}})).To(Equal([]string{
			"--model", model, "--tokens", "256", "--host", "127.0.0.1", "--port", "8080",
			"--mtp-model", filepath.Join(dir, "ds4flash-mtp.gguf"), "--mtp-draft", "2",
		}))
	})

	It("finds the model through ModelPath and passes it as an absolute path", func() {
		model := modelFile("ds4flash.gguf")
		c, err := parseLoad(&pb.ModelOptions{Model: "ds4flash.gguf", ModelPath: filepath.Dir(model)})
		Expect(err).ToNot(HaveOccurred())
		Expect(c.model).To(Equal(model))

		_, err = parseLoad(&pb.ModelOptions{ModelFile: filepath.Join(filepath.Dir(model), "missing.gguf")})
		Expect(err).To(MatchError(ContainSubstring("missing.gguf")))
		_, err = parseLoad(&pb.ModelOptions{})
		Expect(err).To(MatchError("ds4: no model given"))
	})

	It("maps every engine option to its flag, resolving relative paths in the model directory", func() {
		model := modelFile("ds4flash.gguf")
		dir := filepath.Dir(model)
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{
			"mtp_margin:2.5", "prefill_chunk:2048", "power_percent:80",
			"warm_weights:true", "quality", "ssd_streaming:false", "ssd_streaming_cold:on",
			"ssd_streaming_preload_experts:4", "ssd_streaming_cache_experts:8GB",
			"simulate_used_memory:64GB",
			"directional_steering_file:/abs/steer.f32", "directional_steering_attn:-0.5", "directional_steering_ffn:1",
		}})[8:]).To(Equal([]string{
			"--mtp-margin", "2.5", "--prefill-chunk", "2048", "--power", "80",
			"--warm-weights", "--quality", "--ssd-streaming-cold",
			"--ssd-streaming-preload-experts", "4", "--ssd-streaming-cache-experts", "8GB",
			"--simulate-used-memory", "64GB",
			"--dir-steering-file", "/abs/steer.f32", "--dir-steering-attn", "-0.5", "--dir-steering-ffn", "1",
		}))
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"directional_steering_file:steer/v.f32", "ssd_streaming_cache_experts:12"}})[8:]).To(Equal([]string{
			"--ssd-streaming-cache-experts", "12", "--dir-steering-file", filepath.Join(dir, "steer", "v.f32"),
			// The engine got no FFN scale and did not steer; ds4-server would apply 1.
			"--dir-steering-ffn", "0",
		}))
	})

	It("leaves out the flags of the values the engine read as its default, which ds4-server refuses", func() {
		model := modelFile("ds4flash.gguf")
		for _, opt := range []string{
			"mtp_draft:0", "mtp_draft:-1", "mtp_margin:-1",
			"power_percent:0", "power_percent:-5", "power_percent:100", "power_percent:150",
			"prefill_chunk:0", "ssd_streaming_preload_experts:0",
			"simulate_used_memory:0", "simulate_used_memory:0GB",
			"ssd_streaming_cache_experts:0", "ssd_streaming_cache_experts:0GB",
			"mtp_path:", "directional_steering_file:", "kv_cache_dir:",
		} {
			Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{opt}})).To(HaveLen(8), opt)
		}
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"mtp_draft:32", "power_percent:99", "mtp_margin:0"}})[8:]).To(Equal([]string{
			"--mtp-draft", "32", "--mtp-margin", "0", "--power", "99",
		}))
	})

	It("puts the disk KV cache in kv_cache_dir, resolved in the model directory, with its budget and threshold", func() {
		model := modelFile("ds4flash.gguf")
		dir := filepath.Dir(model)
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"kv_cache_dir:kv", "kv_cache_space_mb:8192", "kv_cache_min_tokens:1024"}})[8:]).To(Equal([]string{
			"--kv-disk-dir", filepath.Join(dir, "kv"), "--kv-disk-space-mb", "8192", "--kv-cache-min-tokens", "1024",
		}))
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"kv_cache_dir:/var/cache/ds4"}})[8:]).To(Equal([]string{
			"--kv-disk-dir", "/var/cache/ds4",
		}))
		_, err := parseLoad(&pb.ModelOptions{ModelFile: model, Options: []string{"kv_cache_space_mb:0"}})
		Expect(err).To(MatchError(ContainSubstring("ds4: kv_cache_space_mb must be a whole number")))
	})

	It("turns the ds4_* options into the coordinator flags of distributed mode", func() {
		model := modelFile("ds4flash.gguf")
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"ds4_role:coordinator", "ds4_layers:0:19", "ds4_listen:10.99.0.2:9911"}})[8:]).To(Equal([]string{
			"--role", "coordinator", "--layers", "0:19", "--listen", "10.99.0.2", "9911",
		}))
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"ds4_role:coordinator", "ds4_layers:21:output", "ds4_listen:0.0.0.0:1234"}})[8:]).To(Equal([]string{
			"--role", "coordinator", "--layers", "21:output", "--listen", "0.0.0.0", "1234",
		}))
		// Without the coordinator role they stay single-node.
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"ds4_layers:0:19", "ds4_listen:0.0.0.0:1234"}})).To(HaveLen(8))
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"ds4_role:worker", "ds4_layers:0:19", "ds4_listen:0.0.0.0:1234"}})).To(HaveLen(8))

		for opt, msg := range map[string]string{
			"ds4_layers:19:0":      "ds4: ds4_layers must be START:END with END not below START",
			"ds4_layers:a:b":       "ds4: ds4_layers must be START:END or START:output",
			"ds4_listen:localhost": "ds4: ds4_listen must be HOST:PORT",
		} {
			options := []string{"ds4_role:coordinator", "ds4_layers:0:19", "ds4_listen:0.0.0.0:1234", opt}
			_, err := parseLoad(&pb.ModelOptions{ModelFile: model, Options: options})
			Expect(err).To(MatchError(ContainSubstring(msg)), opt)
		}
		_, err := parseLoad(&pb.ModelOptions{ModelFile: model, Options: []string{"ds4_role:coordinator", "ds4_layers:0:19"}})
		Expect(err).To(MatchError("ds4: ds4_role:coordinator requires ds4_layers and ds4_listen"))
	})

	It("passes expert_profile_path in ds4-server's environment, resolved in the model directory, over the model's variable", func() {
		model := modelFile("ds4flash.gguf")
		environ := func(options ...string) []string {
			c, err := parseLoad(&pb.ModelOptions{
				ModelFile: model,
				Options:   options,
				EnvVars:   map[string]string{"DS4_EXPERT_PROFILE": "from-the-model.json"},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(c.argv(1)).To(HaveLen(8))
			cmd := exec.Command("ds4-server")
			cmd.Env = childEnv(c)
			return cmd.Environ()
		}
		Expect(environ("expert_profile_path:profile.json")).To(And(
			ContainElement("DS4_EXPERT_PROFILE="+filepath.Join(filepath.Dir(model), "profile.json")),
			Not(ContainElement("DS4_EXPERT_PROFILE=from-the-model.json")),
		))
		Expect(environ("expert_profile_path:/var/lib/ds4/profile.json")).To(ContainElement("DS4_EXPERT_PROFILE=/var/lib/ds4/profile.json"))
		Expect(environ()).To(ContainElement("DS4_EXPERT_PROFILE=from-the-model.json"))
	})

	It("waits ds4_route_timeout seconds, 60 by default, for the route of a distributed model only", func() {
		model := modelFile("ds4flash.gguf")
		coordinator := []string{"ds4_role:coordinator", "ds4_layers:0:19", "ds4_listen:0.0.0.0:1234"}
		routeTimeout := func(options ...string) time.Duration {
			c, err := parseLoad(&pb.ModelOptions{ModelFile: model, Options: options})
			Expect(err).ToNot(HaveOccurred())
			Expect(c.args).ToNot(ContainElement(ContainSubstring("route")))
			return c.routeTimeout
		}
		Expect(routeTimeout(coordinator...)).To(Equal(60 * time.Second))
		Expect(routeTimeout(append(coordinator, "ds4_route_timeout:5")...)).To(Equal(5 * time.Second))
		Expect(routeTimeout("ds4_route_timeout:5")).To(BeZero())
		Expect(routeTimeout()).To(BeZero())
		for _, v := range []string{"0", "-3", "soon"} {
			_, err := parseLoad(&pb.ModelOptions{ModelFile: model, Options: append(coordinator, "ds4_route_timeout:"+v)})
			Expect(err).To(MatchError("ds4: ds4_route_timeout must be a positive integer"), v)
		}
	})

	It("ignores unknown options and refuses bad values with the option's name", func() {
		model := modelFile("ds4flash.gguf")
		Expect(argv(&pb.ModelOptions{ModelFile: model, Options: []string{"use_jinja:true", "gpu_layers:99"}})).To(HaveLen(8))

		for opt, msg := range map[string]string{
			"mtp_draft:two":                  "ds4: mtp_draft must be a whole number",
			"power_percent:half":             "ds4: power_percent must be a whole number",
			"prefill_chunk:-1":               "ds4: prefill_chunk must be a whole number from 0",
			"mtp_margin:wide":                "ds4: mtp_margin must be a number",
			"ssd_streaming:maybe":            "ds4: ssd_streaming must be true or false",
			"simulate_used_memory:lots":      "ds4: simulate_used_memory must be an amount of memory",
			"ssd_streaming_cache_experts:-1": "ds4: ssd_streaming_cache_experts must be a number of experts",
			"start_timeout:soon":             "ds4: start_timeout: want seconds",
			// Outside the range ds4-server takes.
			"mtp_margin:2000":                 "ds4: mtp_margin must be at most 1000, which ds4-server accepts",
			"directional_steering_ffn:150":    "ds4: directional_steering_ffn must be from -100 to 100, which ds4-server accepts",
			"directional_steering_attn:-101":  "ds4: directional_steering_attn must be from -100 to 100, which ds4-server accepts",
			"prefill_chunk:4294967295":        "ds4: prefill_chunk must be at most 2147483647, which ds4-server accepts",
			"ssd_streaming_preload_experts:x": "ds4: ssd_streaming_preload_experts must be a whole number from 0",
		} {
			_, err := parseLoad(&pb.ModelOptions{ModelFile: model, Options: []string{opt}})
			Expect(err).To(MatchError(ContainSubstring(msg)), opt)
		}
	})

	It("keeps start_timeout and stop_timeout for the backend and lets the model's environment win", func() {
		DeferCleanup(func() { _ = os.Unsetenv("DS4_TEST_KNOB") })
		Expect(os.Setenv("DS4_TEST_KNOB", "host")).To(Succeed())
		c, err := parseLoad(&pb.ModelOptions{
			ModelFile: modelFile("ds4flash.gguf"),
			Options:   []string{"start_timeout:90", "stop_timeout:2m"},
			EnvVars:   map[string]string{"DS4_TEST_KNOB": "model"},
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(c.startTimeout).To(Equal(90 * time.Second))
		Expect(c.stopTimeout).To(Equal(2 * time.Minute))
		Expect(c.argv(1)).To(HaveLen(8))

		cmd := exec.Command("ds4-server")
		cmd.Env = childEnv(c)
		Expect(cmd.Environ()).To(ContainElement("DS4_TEST_KNOB=model"))
		Expect(cmd.Environ()).ToNot(ContainElement("DS4_TEST_KNOB=host"))
	})
})

var _ = Describe("native programs of the package", func() {
	It("runs a program through the package's lib/ld.so with lib/ first on LD_LIBRARY_PATH, and directly without it", func() {
		dir := GinkgoT().TempDir()
		prog := filepath.Join(dir, "ds4-server")
		lib := filepath.Join(dir, "lib")

		name, args := nativeCommand(prog, []string{"--port", "1"})
		Expect(name).To(Equal(prog))
		Expect(args).To(Equal([]string{"--port", "1"}))
		Expect(nativeEnv(prog, []string{"A=1"})).To(Equal([]string{"A=1"}))

		Expect(os.Mkdir(lib, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(lib, "ld.so"), nil, 0o700)).To(Succeed())
		name, args = nativeCommand(prog, []string{"--port", "1"})
		Expect(name).To(Equal(filepath.Join(lib, "ld.so")))
		Expect(args).To(Equal([]string{prog, "--port", "1"}))
		Expect(nativeEnv(prog, []string{"A=1"})).To(Equal([]string{"A=1", "LD_LIBRARY_PATH=" + lib}))
		Expect(nativeEnv(prog, []string{"LD_LIBRARY_PATH=/opt/x"})).To(HaveExactElements("LD_LIBRARY_PATH=/opt/x", "LD_LIBRARY_PATH="+lib+":/opt/x"))
		// run.sh has put lib/ first already.
		Expect(nativeEnv(prog, []string{"LD_LIBRARY_PATH=" + lib + ":/opt/x"})).To(HaveExactElements("LD_LIBRARY_PATH="+lib+":/opt/x", "LD_LIBRARY_PATH="+lib+":/opt/x"))
	})
})

var _ = Describe("backend against a stub ds4-server", func() {
	var (
		b   *DS4
		log string
	)
	BeforeEach(func() {
		b = NewDS4()
		log = filepath.Join(GinkgoT().TempDir(), "stub.log")
	})
	AfterEach(func() { _ = b.Free() })

	It("starts ds4-server with the model's command line and environment, and stops its process group on Free", func() {
		o := stubOptions("family", map[string]string{"DS4_STUB_LOG": log, "DS4_STUB_ECHO": "from the model"}, "ssd_streaming")
		Expect(b.Load(o)).To(Succeed())
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_READY))
		Expect(b.Busy()).To(BeFalse())

		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("argv --model " + o.ModelFile + " --tokens 256 --host 127.0.0.1 --port "))
		Expect(string(s)).To(ContainSubstring(" --ssd-streaming\n"))
		Expect(string(s)).To(ContainSubstring("env from the model\n"))

		pids := append(loggedPids(log, "pid"), loggedPids(log, "engine")...)
		Expect(pids).To(HaveLen(2))
		Expect(b.Free()).To(Succeed())
		for _, pid := range pids {
			Eventually(func() bool { return pidGone(pid) }, 5*time.Second).Should(BeTrue(), "pid %d outlived Free", pid)
		}
		st, _ = b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_UNINITIALIZED))
		_, _, err := b.ready(context.Background())
		Expect(err).To(HaveOccurred())
	})

	It("stops the running ds4-server before it loads the next model", func() {
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_LOG": log}))).To(Succeed())
		first := b.sc.Pid()
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_LOG": log}))).To(Succeed())
		Expect(pidGone(first)).To(BeTrue())
		Expect(b.sc.Pid()).ToNot(Equal(first))
	})

	It("reports a ds4-server that dies at start with its exit status and last output", func() {
		err := b.Load(stubOptions("startfail", nil))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("exit status 3"))
		Expect(err.Error()).To(ContainSubstring("needs 160 GB of memory"))
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_UNINITIALIZED))
	})

	It("waits for ds4-server to say it listens on its port and to answer GET /v1/models, and gives up after start_timeout, stopping it", func() {
		err := b.Load(stubOptions("neverready", map[string]string{"DS4_STUB_LOG": log}, "start_timeout:1"))
		Expect(err).To(MatchError(And(ContainSubstring("ds4: ds4-server was not ready after 1s"), ContainSubstring("ds4-server: listening on http://127.0.0.1:"))))
		pids := loggedPids(log, "pid")
		Expect(pids).To(HaveLen(1))
		Eventually(func() bool { return pidGone(pids[0]) }, 10*time.Second).Should(BeTrue())

		// Something that answers on the port is not ready until ds4-server
		// has said it listens there.
		err = b.Load(stubOptions("ok", map[string]string{"DS4_STUB_SILENT": "1"}, "start_timeout:1"))
		Expect(err).To(MatchError(ContainSubstring("ds4: ds4-server was not ready after 1s")))
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_LOG": log, "DS4_STUB_LISTEN_DELAY": "1s"}))).To(Succeed())
		s, _ := os.ReadFile(log)
		Expect(string(s)).To(ContainSubstring("said listening\n"))
	})

	It("restarts ds4-server once after a crash", func() {
		mark := filepath.Join(GinkgoT().TempDir(), "crashed")
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_MARK": mark}))).To(Succeed())
		first := b.sc
		resp, err := http.Post(first.BaseURL()+"/stub/crash", "text/plain", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		Eventually(first.Done(), 5*time.Second).Should(BeClosed())
		Expect(first.ExitReason()).To(ContainSubstring("illegal memory access"))
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_ERROR), "a dead ds4-server is not reported healthy")

		sc, _, err := b.ready(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(sc.Pid()).ToNot(Equal(first.Pid()))
		st, _ = b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_READY))
	})

	It("stays unhealthy when the restart fails too, with ds4-server's log in the error and the model's text and the tool call ids cut out of it", func() {
		mark := filepath.Join(GinkgoT().TempDir(), "crashed")
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_MARK": mark, "DS4_STUB_NORESTART": "1", "DS4_STUB_SNIPPET": "1"}))).To(Succeed())
		resp, err := http.Post(b.sc.BaseURL()+"/stub/crash", "text/plain", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		Eventually(b.sc.Done(), 5*time.Second).Should(BeClosed())

		_, _, err = b.ready(context.Background())
		Expect(err).To(MatchError(And(
			ContainSubstring("could not be started again"),
			ContainSubstring("cannot map the model file"),
			ContainSubstring("illegal memory access"),
			ContainSubstring("invalid tool call returned as assistant text finish=stop [text_len=165 saw_start=1 saw_end=0 text_snippet:"),
			ContainSubstring("invalid tool call dsml_snippet:"),
			ContainSubstring("ds4-server: chat ctx=0..57 prefill"),
			ContainSubstring("ds4-server: tool calls ctx=chat n=2 raw_tool_text=0\n"),
			ContainSubstring("ds4-server: chat ctx=0..60 done"),
			ContainSubstring("ds4-server: tool calls ctx=chat n=1 raw_tool_text=1\n"),
		)))
		Expect(err.Error()).ToNot(ContainSubstring("SNIPPET-ANSWER"), "the model's text stays out of the error")
		Expect(err.Error()).ToNot(ContainSubstring("STUBID"), "the ids of the tool calls stay out of the error")
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_ERROR))
		_, _, err = b.ready(context.Background())
		Expect(err).To(MatchError(ContainSubstring("could not be started again")))

		Expect(b.Load(stubOptions("ok", nil))).To(Succeed())
		st, _ = b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_READY), "a new Load clears the broken state")
	})

	It("restarts ds4-server for the next request when the request that restarts it is cancelled", func() {
		mark := filepath.Join(GinkgoT().TempDir(), "crashed")
		Expect(b.Load(stubOptions("ok", map[string]string{"DS4_STUB_MARK": mark, "DS4_STUB_RESTART_DELAY": "1500ms"}))).To(Succeed())
		resp, err := http.Post(b.sc.BaseURL()+"/stub/crash", "text/plain", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		Eventually(b.sc.Done(), 5*time.Second).Should(BeClosed())

		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, _, _ = b.ready(ctx)
		Expect(ctx.Err()).To(HaveOccurred(), "the request was cancelled during the restart")

		_, _, err = b.ready(context.Background())
		Expect(err).ToNot(HaveOccurred())
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_READY))
	})

	It("leaves a crashed ds4-server to the next request when a Free came while its restart waited", func() {
		Expect(b.Load(stubOptions("ok", nil))).To(Succeed())
		resp, err := http.Post(b.sc.BaseURL()+"/stub/crash", "text/plain", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		Eventually(b.sc.Done(), 5*time.Second).Should(BeClosed())

		// The request reads the Free count and then waits for lifeMu, which
		// the test holds; a Free counted meanwhile makes its restart refuse.
		b.lifeMu.Lock()
		refused := make(chan error, 1)
		go func() {
			_, _, err := b.ready(context.Background())
			refused <- err
		}()
		time.Sleep(300 * time.Millisecond)
		b.mu.Lock()
		b.frees++
		b.mu.Unlock()
		b.lifeMu.Unlock()
		Eventually(refused, 5*time.Second).Should(Receive(HaveOccurred()))

		_, _, err = b.ready(context.Background())
		Expect(err).ToNot(HaveOccurred(), "the refused restart left the backend broken")
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_READY))
	})

	It("stops a ds4-server that is still loading when Free comes, without waiting for the load", func() {
		loaded := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			loaded <- b.Load(stubOptions("stubborn", map[string]string{"DS4_STUB_LOG": log, "DS4_STUB_SILENT": "1"}, "start_timeout:20"))
		}()
		Eventually(func() []int { return loggedPids(log, "pid") }, 5*time.Second).Should(HaveLen(1))
		pid := loggedPids(log, "pid")[0]

		freed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			_ = b.Free()
			close(freed)
		}()
		Eventually(freed, 5*time.Second).Should(BeClosed(), "Free waited for the load")
		Expect(pidGone(pid)).To(BeTrue())
		var err error
		Eventually(loaded, time.Second).Should(Receive(&err))
		Expect(err).To(MatchError(ContainSubstring("ds4: ds4-server was stopped while it loaded the model")))
		st, _ := b.Status()
		Expect(st.State).To(Equal(pb.StatusResponse_UNINITIALIZED))
	})

	It("does not start the next model when Free comes while Load stops the previous one", func() {
		Expect(b.Load(stubOptions("stubborn", map[string]string{"DS4_STUB_LOG": log}, "stop_timeout:2"))).To(Succeed())
		loaded := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			loaded <- b.Load(stubOptions("stubborn", map[string]string{"DS4_STUB_LOG": log, "DS4_STUB_SILENT": "1"}, "start_timeout:20"))
		}()
		// The first ds4-server ignores SIGTERM, so the second Load spends
		// stop_timeout stopping it.
		time.Sleep(500 * time.Millisecond)

		freed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			_ = b.Free()
			close(freed)
		}()
		Eventually(freed, 6*time.Second).Should(BeClosed(), "Free waited for the next load")
		var err error
		Eventually(loaded, time.Second).Should(Receive(&err))
		Expect(err).To(MatchError(ContainSubstring("ds4: ds4-server was stopped before it loaded the model")))
		Expect(loggedPids(log, "pid")).To(HaveLen(1), "the next ds4-server never started")
	})

	It("kills a ds4-server that ignores SIGTERM once stop_timeout has passed", func() {
		Expect(b.Load(stubOptions("stubborn", nil, "stop_timeout:1"))).To(Succeed())
		pid := b.sc.Pid()
		start := time.Now()
		Expect(b.Free()).To(Succeed())
		Expect(time.Since(start)).To(BeNumerically(">=", time.Second), "SIGTERM alone must not stop it")
		Eventually(func() bool { return pidGone(pid) }, 5*time.Second).Should(BeTrue())
	})
})
