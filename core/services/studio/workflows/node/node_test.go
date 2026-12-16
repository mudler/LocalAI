package node_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
)

func TestNode(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workflow node contract")
}

// waitConfig is version 2: version 1 called Hours "h".
type waitConfig struct {
	Hours int `json:"hours"`
}

// waiter waits the given hours, then gives "done". It writes nothing.
type waiter struct{}

func (waiter) Info() node.Info {
	return node.Info{Kind: "wait", Label: "automations.kinds.wait", Version: 2}
}
func (waiter) Validate(c waitConfig, _ node.Env) []node.Problem {
	if c.Hours <= 0 {
		return []node.Problem{{Field: "hours", Code: "wait.hours", Message: "hours must be positive"}}
	}
	return nil
}
func (waiter) Ports(waitConfig, node.Env) (in, out []fields.Field) {
	return nil, []fields.Field{{Path: "done", Type: fields.YesNo}}
}
func (waiter) Effects(waitConfig, node.Env) node.Effects { return node.Effects{} }
func (waiter) Run(_ context.Context, env node.Env, c waitConfig, _ node.Values) (node.Result, error) {
	return node.Result{Wait: &node.Wait{Reason: "time", Until: env.Now().Add(time.Duration(c.Hours) * time.Hour)}}, nil
}
func (waiter) Resume(_ context.Context, _ node.Env, _ waitConfig, _ node.Wait, s node.Signal) (node.Result, error) {
	return node.Result{Out: node.Values{"done": s.Type == node.SignalTimeout}}, nil
}
func (waiter) Migrate(old json.RawMessage, from int) (json.RawMessage, error) {
	if from != 1 {
		return nil, errors.New("unknown version")
	}
	var v1 struct {
		H int `json:"h"`
	}
	if err := json.Unmarshal(old, &v1); err != nil {
		return nil, err
	}
	return json.Marshal(waitConfig{Hours: v1.H})
}

// poster writes and has no test run.
type poster struct{}

func (poster) Info() node.Info                                   { return node.Info{Kind: "post", Label: "x", Version: 1} }
func (poster) Validate(struct{}, node.Env) []node.Problem        { return nil }
func (poster) Ports(struct{}, node.Env) (in, out []fields.Field) { return nil, nil }
func (poster) Effects(struct{}, node.Env) node.Effects           { return node.Effects{Writes: true} }
func (poster) Run(context.Context, node.Env, struct{}, node.Values) (node.Result, error) {
	return node.Result{}, nil
}

// porter keeps a secret out of a file.
type porter struct{}

type portConfig struct {
	Secret string `json:"secret"`
	Name   string `json:"name,omitempty"`
}

func (porter) Info() node.Info                                     { return node.Info{Kind: "port", Label: "x", Version: 1} }
func (porter) Validate(portConfig, node.Env) []node.Problem        { return nil }
func (porter) Ports(portConfig, node.Env) (in, out []fields.Field) { return nil, nil }
func (porter) Effects(portConfig, node.Env) node.Effects           { return node.Effects{} }
func (porter) Run(context.Context, node.Env, portConfig, node.Values) (node.Result, error) {
	return node.Result{}, nil
}
func (porter) Port(cfg map[string]any, _ node.Porting) { delete(cfg, "secret") }

type fixed time.Time

func (f fixed) Now() time.Time { return time.Time(f) }

var at = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, waiter{})
	node.Register(r, poster{})
	return r
}

var _ = Describe("Registry", func() {
	ctx := context.Background()
	env := node.Env{Clock: fixed(at)}

	It("strips a key from a file whatever its case, as the config reads it", func() {
		r := node.NewRegistry()
		node.Register(r, porter{})
		k, ok := r.Kind("port")
		Expect(ok).To(BeTrue())
		cfg := map[string]any{"Secret": "s3cret", "NAME": "kept", "other": 1}
		k.Port(cfg, node.Porting{})
		for key := range cfg {
			Expect(strings.EqualFold(key, "secret")).To(BeFalse(), "a key in another case is the same field when the config loads")
		}
		Expect(cfg).To(HaveKeyWithValue("name", "kept"))
		Expect(cfg).To(HaveKeyWithValue("other", 1), "a key the config does not know stays, and the load refuses it")
	})

	It("lists the kinds by id", func() {
		Expect(registry().Kinds()).To(Equal([]node.Info{
			{Kind: "post", Label: "x", Version: 1},
			{Kind: "wait", Label: "automations.kinds.wait", Version: 2},
		}))
	})
	It("panics on a kind registered twice or without an id", func() {
		r := registry()
		Expect(func() { node.Register(r, waiter{}) }).To(Panic())
		Expect(func() { node.Register(node.NewRegistry(), badInfo{}) }).To(Panic())
	})
	It("refuses an unknown kind", func() {
		_, err := registry().Load("nope", 1, nil)
		Expect(err).To(MatchError(node.ErrUnknownKind))
	})
	It("migrates an older config to the current version", func() {
		c, err := registry().Load("wait", 1, json.RawMessage(`{"h":3}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Raw()).To(MatchJSON(`{"hours":3}`))
		res, err := c.Run(ctx, env, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Wait.Until).To(Equal(at.Add(3 * time.Hour)))
	})
	It("refuses an old version without a migrator and a broken config", func() {
		_, err := registry().Load("post", 0, json.RawMessage(`{}`))
		Expect(err).NotTo(HaveOccurred())
		_, err = registry().Load("wait", 2, json.RawMessage(`{"hours":"three"}`))
		Expect(err).To(HaveOccurred())
		_, err = registry().Load("wait", 2, json.RawMessage(`{"hours":1} {}`))
		Expect(err).To(HaveOccurred())
	})
	It("reports problems through the untyped config", func() {
		c, err := registry().Load("wait", 0, json.RawMessage(`{"hours":0}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Validate(env)).To(ConsistOf(HaveField("Code", "wait.hours")))
	})
	It("resumes only a kind that waits", func() {
		c, _ := registry().Load("post", 0, nil)
		_, err := c.Resume(ctx, env, node.Wait{}, node.Signal{Type: node.SignalTimeout})
		Expect(err).To(MatchError(node.ErrNotResumable))
	})
	It("runs Test as Run for a kind that changes nothing, and refuses it otherwise", func() {
		w, _ := registry().Load("wait", 0, json.RawMessage(`{"hours":1}`))
		res, err := w.Test(ctx, env, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Wait).NotTo(BeNil())
		p, _ := registry().Load("post", 0, nil)
		_, err = p.Test(ctx, env, nil)
		Expect(err).To(MatchError(node.ErrNoTest))
	})
	It("does not run, resume or test with a cancelled context", func() {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		w, _ := registry().Load("wait", 0, json.RawMessage(`{"hours":1}`))
		_, err := w.Run(cancelled, env, nil)
		Expect(err).To(MatchError(context.Canceled))
		_, err = w.Resume(cancelled, env, node.Wait{}, node.Signal{})
		Expect(err).To(MatchError(context.Canceled))
		_, err = w.Test(cancelled, env, nil)
		Expect(err).To(MatchError(context.Canceled))
	})
	It("tells changing effects from risky ones", func() {
		Expect(node.Effects{Writes: true}.Changes()).To(BeTrue())
		Expect(node.Effects{Writes: true}.Risky()).To(BeFalse())
		Expect(node.Effects{Deletes: true}.Risky()).To(BeTrue())
		Expect(node.Effects{Reads: true}.Changes()).To(BeFalse())
	})
})

type badInfo struct{ waiter }

func (badInfo) Info() node.Info { return node.Info{Version: 1} }

var _ = Describe("Conformance of a kind that waits", func() {
	nodetest.RunKindSuite(registry(), "wait", func() node.Env { return node.Env{Clock: fixed(at)} }, func() []nodetest.Sample {
		return []nodetest.Sample{{Name: "two hours", Config: json.RawMessage(`{"hours":2}`), Waits: true}}
	})
})
