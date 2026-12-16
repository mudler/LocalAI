package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// fakeConfig drives the fake kind: the engine knows nothing of it.
type fakeConfig struct {
	In  []fields.Field `json:"in,omitempty"`
	Out []fields.Field `json:"out,omitempty"`
	// Give are fixed outputs; Echo copies an input to an output (out <- in).
	Give map[string]any    `json:"give,omitempty"`
	Echo map[string]string `json:"echo,omitempty"`
	// FromEvent copies a field of the received data to an output.
	FromEvent map[string]string `json:"from_event,omitempty"`
	Skip      []string          `json:"skip,omitempty"`
	// GiveExtra gives an output that is not a port.
	GiveExtra bool         `json:"give_extra,omitempty"`
	Effects   node.Effects `json:"effects,omitempty"`
	// Fail: "unavailable", "unclear" or "final"; FailTimes fails only the
	// first calls of an item; FailItems fails only those items.
	Fail      string `json:"fail,omitempty"`
	FailTimes int    `json:"fail_times,omitempty"`
	FailItems []int  `json:"fail_items,omitempty"`
	// Wait returns a Wait, with a deadline WaitFor after now (zero: none).
	Wait    bool          `json:"wait,omitempty"`
	WaitFor time.Duration `json:"wait_for,omitempty"`
	// Block runs until the context ends; Sleep sleeps on the wall clock.
	Block bool `json:"block,omitempty"`
	// BlockFirst blocks the first call of an item only.
	BlockFirst bool          `json:"block_first,omitempty"`
	Sleep      time.Duration `json:"sleep,omitempty"`
	Problem    string        `json:"problem,omitempty"`
	Big        int           `json:"big,omitempty"`
	Panic      bool          `json:"panic,omitempty"`
}

// recorder sees what the fake kind did.
type recorder struct {
	mu      sync.Mutex
	calls   map[string]int // step:item
	order   []string       // steps, in the order of their first call
	inputs  map[string]node.Values
	signals map[string]string
	active  map[string]int
	peak    map[string]int
	keys    []string
	events  []node.Values
	chains  []contract.EventChain
}

func newRecorder() *recorder {
	return &recorder{calls: map[string]int{}, inputs: map[string]node.Values{}, signals: map[string]string{},
		active: map[string]int{}, peak: map[string]int{}}
}

func (r *recorder) callsOf(step string, item int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[fmt.Sprintf("%s:%d", step, item)]
}

func (r *recorder) input(step string, item int) node.Values {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inputs[fmt.Sprintf("%s:%d", step, item)]
}

func (r *recorder) peakOf(step string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.peak[step]
}

func (r *recorder) firstCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.order...)
}

type fakeKind struct{ rec *recorder }

func (fakeKind) Info() node.Info { return node.Info{Kind: "fake", Label: "test.fake", Version: 1} }

// gateKind is the fake kind as a gate, such as a Filter.
type gateKind struct{ fakeKind }

func (gateKind) Info() node.Info {
	return node.Info{Kind: "fakegate", Label: "test.fakegate", Version: 1, Gate: true}
}

func (fakeKind) Validate(c fakeConfig, _ node.Env) []node.Problem {
	if c.Problem != "" {
		return []node.Problem{{Code: "fake.problem", Message: c.Problem}}
	}
	return nil
}

func (fakeKind) Ports(c fakeConfig, _ node.Env) (in, out []fields.Field) { return c.In, c.Out }

func (fakeKind) Effects(c fakeConfig, _ node.Env) node.Effects { return c.Effects }

func (k fakeKind) Run(ctx context.Context, env node.Env, c fakeConfig, in node.Values) (node.Result, error) {
	r := k.rec
	key := fmt.Sprintf("%s:%d", env.Step, env.Item)
	r.mu.Lock()
	r.calls[key]++
	n := r.calls[key]
	if n == 1 && env.Item == 0 {
		r.order = append(r.order, env.Step)
	}
	r.inputs[key] = in
	r.keys = append(r.keys, env.Key)
	r.events = append(r.events, env.Event)
	r.chains = append(r.chains, contract.EventChainFrom(ctx))
	r.active[env.Step]++
	if r.active[env.Step] > r.peak[env.Step] {
		r.peak[env.Step] = r.active[env.Step]
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.active[env.Step]--
		r.mu.Unlock()
	}()
	if c.Panic {
		panic("boom")
	}
	if c.Sleep > 0 {
		time.Sleep(c.Sleep)
	}
	if c.Block || (c.BlockFirst && n == 1) {
		<-ctx.Done()
		return node.Result{}, ctx.Err()
	}
	fails := c.Fail != "" && (c.FailTimes == 0 || n <= c.FailTimes)
	if len(c.FailItems) > 0 {
		fails = false
		for _, i := range c.FailItems {
			if i == env.Item {
				fails = c.Fail != ""
			}
		}
	}
	if fails {
		switch c.Fail {
		case "unavailable":
			return node.Result{}, fmt.Errorf("%w: the add-on is not running", node.ErrUnavailable)
		case "unclear":
			return node.Result{}, fmt.Errorf("%w: the connection dropped", node.ErrUnclear)
		default:
			return node.Result{}, fmt.Errorf("refused")
		}
	}
	if c.Wait {
		w := &node.Wait{Reason: "chat", Data: json.RawMessage(`{"chat":"c1"}`)}
		if c.WaitFor > 0 {
			w.Until = env.Now().Add(c.WaitFor)
		}
		return node.Result{Wait: w}, nil
	}
	out := give(c, in)
	for o, k := range c.FromEvent {
		out[o] = env.Event[k]
	}
	return node.Result{Out: out, Skip: c.Skip}, nil
}

func give(c fakeConfig, in node.Values) node.Values {
	out := node.Values{}
	for k, v := range c.Give {
		out[k] = v
	}
	for o, i := range c.Echo {
		if v, ok := in[i]; ok {
			out[o] = v
		}
	}
	if c.Big > 0 {
		b := make([]byte, c.Big)
		for i := range b {
			b[i] = 'x'
		}
		out["big"] = string(b)
	}
	if c.GiveExtra {
		out["not_a_port"] = 1
	}
	return out
}

func (k fakeKind) Resume(_ context.Context, env node.Env, c fakeConfig, w node.Wait, s node.Signal) (node.Result, error) {
	k.rec.mu.Lock()
	k.rec.signals[fmt.Sprintf("%s:%d", env.Step, env.Item)] = s.Type + ":" + string(w.Data)
	k.rec.mu.Unlock()
	if s.Out != nil {
		return node.Result{Out: s.Out}, nil
	}
	return node.Result{Out: give(c, nil), Skip: c.Skip}, nil
}

func (k fakeKind) Test(_ context.Context, _ node.Env, c fakeConfig, in node.Values) (node.Result, error) {
	return node.Result{Out: node.Values{"tested": true, "echo": in["x"]}}, nil
}

// fakeClock is a clock that tests move.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type rig struct {
	e     *engine.Engine
	s     store.Store
	clock *fakeClock
	rec   *recorder
	kinds *node.Registry
}

func newRig(opts ...func(*engine.Options)) *rig {
	s, err := store.NewJSON("")
	Expect(err).NotTo(HaveOccurred())
	return newRigOn(s, newRecorder(), &fakeClock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}, opts...)
}

func newRigOn(s store.Store, rec *recorder, clock *fakeClock, opts ...func(*engine.Options)) *rig {
	kinds := node.NewRegistry()
	node.Register[fakeConfig](kinds, fakeKind{rec: rec})
	node.Register[fakeConfig](kinds, gateKind{fakeKind{rec: rec}})
	o := engine.Options{Store: s, Kinds: kinds, Clock: clock, SweepEvery: time.Hour}
	for _, f := range opts {
		f(&o)
	}
	e, err := engine.New(o)
	Expect(err).NotTo(HaveOccurred())
	return &rig{e: e, s: s, clock: clock, rec: rec, kinds: kinds}
}

func cfg(c fakeConfig) json.RawMessage {
	raw, err := json.Marshal(c)
	Expect(err).NotTo(HaveOccurred())
	return raw
}

func text(path string) fields.Field { return fields.Field{Path: path, Type: fields.Text} }

func fake(id string, c fakeConfig, mods ...func(*workflows.Step)) workflows.Step {
	s := workflows.Step{ID: id, Kind: "fake", ConfigVersion: 1, Config: cfg(c)}
	for _, m := range mods {
		m(&s)
	}
	return s
}

func link(from, field, to, input string) workflows.Link {
	return workflows.Link{From: from, Field: field, To: to, Input: input}
}

func then(from, to string) workflows.Link { return workflows.Link{From: from, To: to} }

func flow(steps []workflows.Step, links ...workflows.Link) workflows.Workflow {
	return workflows.Workflow{ID: "w1", Owner: "u1", Name: "Test", Enabled: true, Steps: steps, Links: links,
		KeepDetails: engine.DefaultKeepDetails}
}

// save stores a workflow with no problem.
func (r *rig) save(w workflows.Workflow) workflows.Workflow {
	saved, ps, err := r.e.Save(context.Background(), w)
	Expect(err).NotTo(HaveOccurred())
	Expect(ps).To(BeEmpty())
	return saved
}

func (r *rig) start(ctx context.Context, w workflows.Workflow, input map[string]any) workflows.Run {
	run, err := r.e.Start(ctx, engine.StartRequest{WorkflowID: w.ID, Input: input})
	Expect(err).NotTo(HaveOccurred())
	return run
}

// settle makes passes until the run ends, or until it stops changing.
func (r *rig) settle(id string) workflows.Run {
	ctx := context.Background()
	var run workflows.Run
	for range 200 {
		Expect(r.e.Pass(ctx)).To(Succeed())
		r.e.Drain()
		var err error
		run, err = r.s.GetRun(ctx, id)
		Expect(err).NotTo(HaveOccurred())
		if run.Status.Finished() {
			Expect(r.e.Pass(ctx)).To(Succeed()) // records the results of stopped steps
			r.e.Drain()
			return run
		}
	}
	return run
}

// passes makes n passes and drains between them.
func (r *rig) passes(n int) workflows.Run {
	for range n {
		Expect(r.e.Pass(context.Background())).To(Succeed())
		r.e.Drain()
	}
	return workflows.Run{}
}

func (r *rig) run(id string) workflows.Run {
	run, err := r.s.GetRun(context.Background(), id)
	Expect(err).NotTo(HaveOccurred())
	return run
}

// record is the step record of a step.
func (r *rig) record(runID, step string) workflows.StepRun {
	srs, err := r.s.StepRuns(context.Background(), runID)
	Expect(err).NotTo(HaveOccurred())
	for _, sr := range srs {
		if sr.StepID == step && sr.Item == workflows.StepRecord {
			return sr
		}
	}
	Fail("no record of step " + step)
	return workflows.StepRun{}
}

func (r *rig) attempts(runID, step string) []workflows.StepRun {
	srs, err := r.s.StepRuns(context.Background(), runID)
	Expect(err).NotTo(HaveOccurred())
	var out []workflows.StepRun
	for _, sr := range srs {
		if sr.StepID == step && sr.Item != workflows.StepRecord {
			out = append(out, sr)
		}
	}
	return out
}

func (r *rig) eventTypes(runID string) []string {
	evs, err := r.s.Events(context.Background(), runID, 0, 0)
	Expect(err).NotTo(HaveOccurred())
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Type
	}
	return out
}

func (r *rig) events(runID, typ string) []workflows.RunEvent {
	evs, err := r.s.Events(context.Background(), runID, 0, 0)
	Expect(err).NotTo(HaveOccurred())
	var out []workflows.RunEvent
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func outputOf(sr workflows.StepRun) map[string]any {
	var m map[string]any
	Expect(json.Unmarshal(sr.Output, &m)).To(Succeed())
	return m
}
