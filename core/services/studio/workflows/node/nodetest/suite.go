// Package nodetest checks a kind of step against the node contract.
//
// Every kind runs RunKindSuite in its own tests, with the samples in its
// testdata folder (LoadSamples). The suite checks what the engine relies
// on: the config round trip, stable ports, declared effects, cancel, and a
// wait that survives a reload of the config.
package nodetest

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Sample is one config of a kind with inputs to run it on.
type Sample struct {
	Name   string          `json:"name"`
	Config json.RawMessage `json:"config"`
	In     node.Values     `json:"in,omitempty"`
	// Out, when set, are the outputs that Run must give, compared as JSON.
	Out node.Values `json:"out,omitempty"`
	// Skip, when set, are the out fields that Run must leave untaken.
	Skip []string `json:"skip,omitempty"`
	// Waits says that Run returns a Wait.
	Waits bool `json:"waits,omitempty"`
}

// LoadSamples reads every *.json file of dir as a Sample. Numbers in the
// inputs stay json.Number, as in received data.
func LoadSamples(dir string) []Sample {
	// Read through an fs.FS rooted at dir, so a sample can only be a file
	// of that folder.
	files := os.DirFS(dir)
	paths, err := fs.Glob(files, "*.json")
	Expect(err).NotTo(HaveOccurred())
	Expect(paths).NotTo(BeEmpty(), "no samples in %s", dir)
	sort.Strings(paths)
	out := make([]Sample, 0, len(paths))
	for _, p := range paths {
		raw, err := fs.ReadFile(files, p)
		Expect(err).NotTo(HaveOccurred())
		doc, err := fields.Decode(raw)
		Expect(err).NotTo(HaveOccurred(), p)
		var s Sample
		Expect(json.Unmarshal(raw, &s)).To(Succeed(), p)
		if m, ok := doc.(map[string]any); ok {
			if in, ok := m["in"].(map[string]any); ok {
				s.In = in
			}
		}
		if s.Name == "" {
			s.Name = filepath.Base(p)
		}
		out = append(out, s)
	}
	return out
}

// NewEnv gives the Env for one spec, with fakes for what the kind needs.
type NewEnv func() node.Env

// RunKindSuite checks the kind registered as kindID in r with the samples.
// Call it inside a Describe of the kind's test suite. samples is called
// when the specs run, so it may read files with LoadSamples.
func RunKindSuite(r *node.Registry, kindID string, newEnv NewEnv, samples func() []Sample) {
	ctx := context.Background()

	It("is registered with an id, a label and a version", func() {
		k, ok := r.Kind(kindID)
		Expect(ok).To(BeTrue())
		info := k.Info()
		Expect(info.Kind).To(Equal(kindID))
		Expect(info.Label).NotTo(BeEmpty())
		Expect(info.Version).To(BeNumerically(">=", 1))
	})

	It("refuses an unknown config field and a newer config version", func() {
		k, _ := r.Kind(kindID)
		_, err := k.Load(json.RawMessage(`{"no_such_field_in_any_kind":1}`), 0)
		Expect(err).To(HaveOccurred())
		_, err = k.Load(json.RawMessage(`{}`), k.Info().Version+1)
		Expect(err).To(MatchError(node.ErrNewerConfig))
	})

	It("passes every sample", func() {
		k, _ := r.Kind(kindID)
		for _, s := range samples() {
			By(s.Name)
			env := newEnv()
			c, err := k.Load(s.Config, k.Info().Version)
			Expect(err).NotTo(HaveOccurred(), s.Name)

			// The config survives a round trip unchanged.
			again, err := k.Load(c.Raw(), 0)
			Expect(err).NotTo(HaveOccurred(), s.Name)
			Expect(again.Raw()).To(MatchJSON(c.Raw()), s.Name)

			Expect(c.Validate(env)).To(BeEmpty(), s.Name)

			// Ports are valid and depend on the config only.
			in, out := c.Ports(env)
			Expect(fields.CheckPorts(in)).To(Succeed(), s.Name)
			Expect(fields.CheckPorts(out)).To(Succeed(), s.Name)
			in2, out2 := again.Ports(newEnv())
			Expect(in2).To(Equal(in), s.Name)
			Expect(out2).To(Equal(out), s.Name)

			// Effects are stable, and a kind that changes things has a test run.
			eff := c.Effects(env)
			Expect(again.Effects(newEnv())).To(Equal(eff), s.Name)
			if eff.Changes() {
				_, err := c.Test(ctx, newEnv(), s.In)
				Expect(errors.Is(err, node.ErrNoTest)).To(BeFalse(), "%s: a kind that changes things needs a Tester", s.Name)
			}

			// A cancelled run returns the context's error.
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			_, err = c.Run(cancelled, newEnv(), s.In)
			Expect(err).To(MatchError(context.Canceled), s.Name)

			res, err := c.Run(ctx, env, s.In)
			Expect(err).NotTo(HaveOccurred(), s.Name)
			names := make([]string, len(out))
			for i, f := range out {
				names[i] = f.Path
			}
			if res.Wait != nil {
				Expect(s.Waits).To(BeTrue(), "%s: Run waited", s.Name)
				Expect(res.Out).To(BeEmpty(), s.Name)
				Expect(res.Skip).To(BeEmpty(), s.Name)
				checkResume(ctx, k, c, *res.Wait, newEnv())
				continue
			}
			Expect(s.Waits).To(BeFalse(), "%s: Run did not wait", s.Name)
			for name := range res.Out {
				Expect(slices.Contains(names, name)).To(BeTrue(), "%s: output %q is not an out port", s.Name, name)
			}
			for _, name := range res.Skip {
				Expect(slices.Contains(names, name)).To(BeTrue(), "%s: skipped %q is not an out port", s.Name, name)
				Expect(res.Out).NotTo(HaveKey(name), "%s: %q is both given and skipped", s.Name, name)
			}
			if s.Out != nil {
				outs := res.Out
				if outs == nil {
					outs = node.Values{}
				}
				got, _ := json.Marshal(outs)
				want, _ := json.Marshal(s.Out)
				Expect(got).To(MatchJSON(want), s.Name)
			}
			if s.Skip != nil {
				Expect(res.Skip).To(ConsistOf(s.Skip), s.Name)
			}
		}
	})
}

// checkResume stores the wait as the engine does, loads the config again as
// after a restart, and resumes it with a timeout.
func checkResume(ctx context.Context, k node.Kind, c node.Config, w node.Wait, env node.Env) {
	raw, err := json.Marshal(w)
	Expect(err).NotTo(HaveOccurred())
	var stored node.Wait
	Expect(json.Unmarshal(raw, &stored)).To(Succeed())
	reloaded, err := k.Load(c.Raw(), 0)
	Expect(err).NotTo(HaveOccurred())
	res, err := reloaded.Resume(ctx, env, stored, node.Signal{Type: node.SignalTimeout})
	Expect(errors.Is(err, node.ErrNotResumable)).To(BeFalse(), "a kind that waits must resume")
	if err == nil {
		Expect(res.Wait == nil || !res.Wait.Until.IsZero()).To(BeTrue(), "a wait after a timeout needs a new deadline")
	}
}
