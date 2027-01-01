package lineengine_test

// The tests run this test binary as the engine: TestMain re-executes it as a
// small stub that speaks the line protocol when LINEENGINE_STUB is set.
//
// Stub modes:
//
//	ok       READY 128 stop multi=2, then answer each request line with the
//	         tokens in STUB_TOKENS, a logprob line per token (prefix STUB_LP,
//	         when the request line contains "lp") and a DONE line
//	nostop   like ok, but READY has no "stop"
//	noready  never prints READY
//	errexit  prints "ERR why-stdout" and "why-stderr", exits with status 1
//	err      answers each request with ERR
//	hang     ignores STOP and never ends a request
//	batch    the slot protocol (see batch_test.go)

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/lineengine"
)

func TestLineengine(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "lineengine suite")
}

func TestMain(m *testing.M) {
	if mode := os.Getenv("LINEENGINE_STUB"); mode != "" {
		runStub(mode)
		return
	}
	os.Exit(m.Run())
}

func runStub(mode string) {
	if mode == "batch" {
		runBatchStub()
		return
	}
	out := bufio.NewWriter(os.Stdout)
	say := func(f string, a ...any) {
		_, _ = fmt.Fprintf(out, f+"\n", a...)
		_ = out.Flush()
	}
	switch mode {
	case "noready":
		time.Sleep(time.Hour)
	case "errexit":
		say("ERR why-stdout")
		fmt.Fprintln(os.Stderr, "why-stderr")
		os.Exit(1)
	case "nostop":
		say("READY 128")
	default:
		say("INFO stub args=%s", strings.Join(os.Args[1:], ","))
		say("READY 128 stop multi=2")
	}
	prefix := os.Getenv("STUB_LP")
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		l := in.Text()
		switch {
		case l == "QUIT":
			return
		case l == "STOP":
			// The stub answers each request at once, so a STOP always comes
			// after the request ended. An idle engine prints nothing for it.
			continue
		case mode == "err":
			say("ERR bad request")
		case mode == "hang":
		default:
			say("PP 1 2")
			for _, t := range strings.Split(os.Getenv("STUB_TOKENS"), ",") {
				say("T %s", t)
				if strings.Contains(l, "lp") {
					say("%s -0.5 %s:-0.5 9:-1.5", prefix, t)
				}
			}
			say("DONE 3 5 stop extra1 extra2")
		}
	}
}

type req struct {
	line string
	lp   bool
}

func (r req) Line() string        { return r.line }
func (r req) WantsLogprobs() bool { return r.lp }

func config(mode string, env ...string) lineengine.Config {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return lineengine.Config{
		Name:         "stub",
		Path:         exe,
		Env:          append([]string{"LINEENGINE_STUB=" + mode}, env...),
		ReadyTimeout: 5 * time.Second,
		StopTimeout:  5 * time.Second,
	}
}

// parseLP reads "<prefix> <lp> [id:lp ...]".
func parseLP(l string, t *lineengine.Token) {
	f := strings.Fields(l)
	t.HasLP, t.LP, t.Top = false, 0, nil
	if len(f) < 2 {
		return
	}
	t.LP, _ = strconv.ParseFloat(f[1], 64)
	t.HasLP = true
	for _, a := range f[2:] {
		id, lp, ok := strings.Cut(a, ":")
		if !ok {
			continue
		}
		i, _ := strconv.Atoi(id)
		v, _ := strconv.ParseFloat(lp, 64)
		t.Top = append(t.Top, lineengine.Alt{ID: i, LP: v})
	}
}

func parseDone(l string) lineengine.Result {
	f := strings.Fields(l)
	n, _ := strconv.Atoi(f[1])
	return lineengine.Result{Produced: n, Finish: f[3]}
}

func collect(ids *[]int) func(lineengine.Token) error {
	return func(t lineengine.Token) error { *ids = append(*ids, t.ID); return nil }
}

func start(cfg lineengine.Config, p lineengine.Protocol) *lineengine.Engine {
	e, err := lineengine.Start(cfg, p)
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(e.Close)
	return e
}

func noop(lineengine.Token) error { return nil }

var _ = Describe("lineengine", func() {
	It("reads READY and serves requests", func() {
		cfg := config("ok", "STUB_TOKENS=4,5,6")
		cfg.Args = []string{"--model", "x"}
		cfg.ServeArgs = []string{"--serve", "--batch"}
		e := start(cfg, lineengine.Protocol{ParseDone: parseDone})
		Expect(e.CtxLen()).To(Equal(128))
		Expect(e.CanStop()).To(BeTrue())
		Expect(e.Ready().Words).To(Equal([]string{"stop", "multi=2"}))

		var ids []int
		res, err := e.Generate(context.Background(), req{line: "GEN 3"}, collect(&ids))
		Expect(err).ToNot(HaveOccurred())
		Expect(ids).To(Equal([]int{4, 5, 6}))
		Expect(res.Produced).To(Equal(3))
		Expect(res.Finish).To(Equal("stop"))
		// Fields the parser does not read stay available as text.
		Expect(res.Raw).To(Equal("DONE 3 5 stop extra1 extra2"))
		Expect(res.Fields).To(HaveLen(6))
		Expect(res.Fields[5]).To(Equal("extra2"))

		// The same engine serves a second request.
		ids = nil
		_, err = e.Generate(context.Background(), req{line: "GEN 1"}, collect(&ids))
		Expect(err).ToNot(HaveOccurred())
		Expect(ids).To(HaveLen(3))
	})

	It("keeps the raw DONE line when there is no parser", func() {
		e := start(config("ok", "STUB_TOKENS=1"), lineengine.Protocol{})
		res, err := e.Generate(context.Background(), req{line: "GEN"}, noop)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Raw).To(Equal("DONE 3 5 stop extra1 extra2"))
		Expect(res.Produced).To(BeZero())
	})

	DescribeTable("takes the logprob prefix from the protocol",
		func(prefix string) {
			e := start(config("ok", "STUB_TOKENS=7,8", "STUB_LP="+prefix),
				lineengine.Protocol{LogprobPrefix: prefix, ParseLogprob: parseLP})
			var got []lineengine.Token
			_, err := e.Generate(context.Background(), req{line: "GEN lp", lp: true}, func(tk lineengine.Token) error {
				got = append(got, tk)
				return nil
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(HaveLen(2))
			Expect(got[0].ID).To(Equal(7))
			Expect(got[0].HasLP).To(BeTrue())
			Expect(got[0].LP).To(Equal(-0.5))
			Expect(got[0].Top).To(HaveLen(2))
			Expect(got[1].Top[1].ID).To(Equal(9))
		},
		Entry("LP", "LP"),
		Entry("P", "P"),
	)

	It("skips a logprob line of another prefix", func() {
		// The engine prints "LP ..." but this client listens for "P": the
		// tokens come without logprobs and the stream stays in step.
		e := start(config("ok", "STUB_TOKENS=7,8", "STUB_LP=LP"),
			lineengine.Protocol{LogprobPrefix: "P", ParseLogprob: parseLP})
		var got []lineengine.Token
		_, err := e.Generate(context.Background(), req{line: "GEN lp", lp: true}, func(tk lineengine.Token) error {
			got = append(got, tk)
			return nil
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(HaveLen(2))
		Expect(got[0].HasLP).To(BeFalse())
		Expect(got[1].HasLP).To(BeFalse())
	})

	It("reads READY without stop", func() {
		e := start(config("nostop"), lineengine.Protocol{})
		Expect(e.CanStop()).To(BeFalse())
		Expect(e.CtxLen()).To(Equal(128))
	})

	It("uses the ready parser of the protocol", func() {
		e := start(config("ok"), lineengine.Protocol{ParseReady: func(l string) (lineengine.Ready, error) {
			return lineengine.Ready{CtxLen: 7, Words: strings.Fields(l)}, nil
		}})
		Expect(e.CtxLen()).To(Equal(7))
		Expect(e.CanStop()).To(BeFalse())
	})

	It("times out waiting for READY", func() {
		cfg := config("noready")
		cfg.ReadyTimeout = 300 * time.Millisecond
		_, err := lineengine.Start(cfg, lineengine.Protocol{})
		Expect(errors.Is(err, lineengine.ErrNotReady)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("stub engine did not report READY")))
	})

	It("keeps both reasons of a failed start", func() {
		for i := 0; i < 50; i++ {
			_, err := lineengine.Start(config("errexit"), lineengine.Protocol{})
			Expect(errors.Is(err, lineengine.ErrEngineDied)).To(BeTrue(), "start %d: %v", i, err)
			Expect(err.Error()).To(ContainSubstring("stub engine exited"))
			Expect(err.Error()).To(ContainSubstring("why-stdout"))
			Expect(err.Error()).To(ContainSubstring("why-stderr"))
		}
	})

	It("refuses a relative executable path", func() {
		cfg := config("ok")
		cfg.Path = "relative/path"
		_, err := lineengine.Start(cfg, lineengine.Protocol{})
		Expect(err).To(HaveOccurred())
	})

	It("ends a request on ERR and keeps serving", func() {
		e := start(config("err"), lineengine.Protocol{})
		_, err := e.Generate(context.Background(), req{line: "GEN"}, noop)
		Expect(err).To(MatchError("stub engine: bad request"))
		Expect(e.Alive()).To(BeTrue())
	})

	It("stops a cancelled request and stays in step", func() {
		e := start(config("ok", "STUB_TOKENS=1,2,3"), lineengine.Protocol{ParseDone: parseDone})
		ctx, cancel := context.WithCancel(context.Background())
		_, err := e.Generate(ctx, req{line: "GEN"}, func(lineengine.Token) error {
			cancel()
			return nil
		})
		// The stub ends the request by itself in the same step, so the DONE
		// line or the context error may come back.
		if err != nil {
			Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		}
		var ids []int
		_, err = e.Generate(context.Background(), req{line: "GEN"}, collect(&ids))
		Expect(err).ToNot(HaveOccurred())
		Expect(ids).To(HaveLen(3))
	})

	It("returns the error of the token callback", func() {
		e := start(config("ok", "STUB_TOKENS=1,2,3"), lineengine.Protocol{})
		boom := errors.New("boom")
		_, err := e.Generate(context.Background(), req{line: "GEN"}, func(lineengine.Token) error { return boom })
		Expect(errors.Is(err, boom)).To(BeTrue())
	})

	It("kills an engine that ignores STOP", func() {
		cfg := config("hang")
		cfg.StopTimeout = 400 * time.Millisecond
		cfg.StopResend = 50 * time.Millisecond
		e := start(cfg, lineengine.Protocol{})
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := e.Generate(ctx, req{line: "GEN"}, noop)
		Expect(err).To(MatchError(ContainSubstring("stub engine did not finish within")))
		Expect(e.Alive()).To(BeFalse())
		_, err = e.Generate(context.Background(), req{line: "GEN"}, noop)
		Expect(errors.Is(err, lineengine.ErrEngineDied)).To(BeTrue())
	})

	It("ends the engine on Close", func() {
		e := start(config("ok"), lineengine.Protocol{})
		Expect(e.Pid()).ToNot(BeZero())
		e.Close()
		Expect(e.Alive()).To(BeFalse())
	})
})

var _ = Describe("option helpers", func() {
	It("splits options, repeated keys and arguments", func() {
		kv, many := lineengine.SplitOptions([]string{" a : 1 ", "env:X=1", "env:Y=2", "b", "a:2"}, "env")
		Expect(kv).To(Equal(map[string]string{"a": "2", "b": ""}))
		Expect(many["env"]).To(Equal([]string{"X=1", "Y=2"}))
		Expect(lineengine.SplitArgs(" --a  b ")).To(Equal([]string{"--a", "b"}))
	})

	It("reads positive durations", func() {
		d, err := lineengine.PositiveDuration(map[string]string{"t": "2s"}, "t", time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(d).To(Equal(2 * time.Second))
		d, err = lineengine.PositiveDuration(nil, "t", time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(d).To(Equal(time.Minute))
		for _, v := range []string{"x", "0s", "-1s"} {
			_, err := lineengine.PositiveDuration(map[string]string{"t": v}, "t", time.Minute)
			Expect(err).To(MatchError(fmt.Sprintf("bad t %q", v)))
		}
	})

	It("parses READY lines", func() {
		r, err := lineengine.ParseReady("READY 64 stop multi=4")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.CtxLen).To(Equal(64))
		Expect(r.CanStop).To(BeTrue())
		Expect(r.Words).To(Equal([]string{"stop", "multi=4"}))
		for _, bad := range []string{"READY", "READY x", "READY 0"} {
			_, err := lineengine.ParseReady(bad)
			Expect(err).To(HaveOccurred(), bad)
		}
	})
})
