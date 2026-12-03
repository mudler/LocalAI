package engine

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Problem is something wrong with a workflow: with one step, one link, or
// the whole workflow. A Fatal problem refuses the save; any problem keeps
// the workflow from being turned on.
type Problem struct {
	// Step is the id of the step it is about; empty: not one step.
	Step string `json:"step,omitempty"`
	// Link is the index of the link in Workflow.Links it is about.
	Link *int `json:"link,omitempty"`
	// Fatal: the graph cannot be stored like this (a loop, a line to a step
	// that does not exist, two steps with one id).
	Fatal bool `json:"fatal,omitempty"`
	node.Problem
}

func (p Problem) String() string {
	at := ""
	switch {
	case p.Link != nil:
		at = fmt.Sprintf("link %d: ", *p.Link)
	case p.Step != "":
		at = fmt.Sprintf("step %s: ", p.Step)
	}
	if p.Field != "" {
		at += p.Field + ": "
	}
	return at + p.Message
}

// Fatal tells whether any problem refuses the save.
func Fatal(ps []Problem) bool {
	for _, p := range ps {
		if p.Fatal {
			return true
		}
	}
	return false
}

// plan is a checked workflow version, ready to run.
type plan struct {
	wf    workflows.Workflow
	steps map[string]*stepPlan
	// order is a topological order of the steps, ties broken by their place
	// on the canvas (left to right, then top to bottom), then their order.
	order []string
}

type stepPlan struct {
	step workflows.Step
	idx  int
	// cfg is nil when the kind is unknown or the config does not load.
	cfg     node.Config
	loadErr error
	in      []fields.Field
	// kindOut are the out fields of the kind for one item; out are the out
	// fields that lines leave from: lists of them for a for-each step, and
	// the "If rejected" output.
	kindOut []fields.Field
	out     []fields.Field
	effects node.Effects
	// links are the incoming links, data links are those with a Field.
	links []workflows.Link
}

func (sp *stepPlan) each() bool { return sp.step.Each != nil }

func problem(step string, field, code, msg string) Problem {
	return Problem{Step: step, Problem: node.Problem{Field: field, Code: code, Message: msg}}
}

func linkProblem(i int, fatal bool, code, msg string) Problem {
	return Problem{Link: &i, Fatal: fatal, Problem: node.Problem{Code: code, Message: msg}}
}

// build checks a workflow and returns its plan. The plan is nil when a
// problem is fatal.
func build(kinds *node.Registry, w workflows.Workflow, env node.Env) (*plan, []Problem) {
	var ps []Problem
	p := &plan{wf: w, steps: map[string]*stepPlan{}}
	if len(w.Steps) > MaxSteps {
		ps = append(ps, Problem{Fatal: true, Problem: node.Problem{Field: "steps", Code: "workflow.too_many_steps", Message: fmt.Sprintf("a workflow has at most %d steps", MaxSteps)}})
	}
	if len(w.Links) > MaxLinks {
		ps = append(ps, Problem{Fatal: true, Problem: node.Problem{Field: "links", Code: "workflow.too_many_links", Message: fmt.Sprintf("a workflow has at most %d lines", MaxLinks)}})
	}
	if len(ps) > 0 {
		return nil, ps
	}

	for i, s := range w.Steps {
		switch {
		case s.ID == "" || len(s.ID) > 128:
			ps = append(ps, Problem{Fatal: true, Problem: node.Problem{Field: fmt.Sprintf("steps.%d.id", i), Code: "step.bad_id", Message: "a step needs an id of at most 128 characters"}})
			continue
		case p.steps[s.ID] != nil:
			ps = append(ps, Problem{Step: s.ID, Fatal: true, Problem: node.Problem{Field: "id", Code: "step.duplicate_id", Message: fmt.Sprintf("two steps have the id %q", s.ID)}})
			continue
		}
		sp := &stepPlan{step: s, idx: i}
		p.steps[s.ID] = sp
		ps = append(ps, checkStep(kinds, sp, env)...)
	}

	ps = append(ps, checkLinks(p, w.Links)...)
	if !Fatal(ps) {
		order, ok := topoOrder(p, w.Links)
		if !ok {
			ps = append(ps, Problem{Fatal: true, Problem: node.Problem{Code: "graph.loop", Message: "the lines make a loop: a step cannot lead back to an earlier one"}})
		}
		p.order = order
	}
	ps = append(ps, checkLimits(w)...)
	for _, id := range sortedIDs(p) {
		a := p.steps[id].step.Ask
		if a == nil {
			continue
		}
		for _, who := range a.Who {
			switch {
			case who != WhoOwner && who != WhoProject:
				ps = append(ps, problem(id, "ask.who", "ask.bad_who", `the people asked are "owner" or "project"`))
			case who == WhoProject && w.ProjectID == "":
				ps = append(ps, problem(id, "ask.who", "ask.no_project", "the workflow belongs to no project: only you can be asked"))
			}
		}
	}
	if Fatal(ps) {
		return nil, ps
	}
	return p, ps
}

func sortedIDs(p *plan) []string {
	ids := make([]string, 0, len(p.steps))
	for id := range p.steps {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return p.steps[ids[i]].idx < p.steps[ids[j]].idx })
	return ids
}

func checkStep(kinds *node.Registry, sp *stepPlan, env node.Env) []Problem {
	var ps []Problem
	s := sp.step
	cfg, err := kinds.Load(s.Kind, s.ConfigVersion, s.Config)
	if err != nil {
		sp.loadErr = err
		ps = append(ps, problem(s.ID, "config", "step.bad_config", err.Error()))
	} else {
		sp.cfg = cfg
		env.Step = s.ID
		for _, kp := range cfg.Validate(env) {
			ps = append(ps, Problem{Step: s.ID, Problem: kp})
		}
		sp.in, sp.kindOut = cfg.Ports(env)
		sp.effects = cfg.Effects(env)
	}
	if s.TimeLimit < 0 {
		ps = append(ps, problem(s.ID, "time_limit", "step.bad_time_limit", "the time limit cannot be negative"))
	}
	if s.Retry.Attempts < 0 || s.Retry.Attempts > MaxRetries {
		ps = append(ps, problem(s.ID, "retry.attempts", "step.bad_retry", fmt.Sprintf("a step is tried again 0 to %d times", MaxRetries)))
	}
	if s.Retry.Backoff < 0 || s.Retry.Backoff > MaxBackoff {
		ps = append(ps, problem(s.ID, "retry.backoff", "step.bad_backoff", fmt.Sprintf("the wait before a new try is 0 to %s", MaxBackoff)))
	}
	if e := s.Each; e != nil {
		switch {
		case e.Field == "":
			ps = append(ps, problem(s.ID, "each.field", "each.no_field", "choose the list to run the step for"))
		case sp.cfg != nil:
			if _, ok := fields.Find(sp.in, e.Field); !ok || strings.Contains(e.Field, ".") {
				ps = append(ps, problem(s.ID, "each.field", "each.unknown_field", fmt.Sprintf("the step takes no input %q", e.Field)))
			}
		}
		if e.Cap < 0 || e.Cap > EachCap {
			ps = append(ps, problem(s.ID, "each.cap", "each.bad_cap", fmt.Sprintf("a step runs for at most %d items", EachCap)))
		}
		if e.Parallel < 0 || e.Parallel > EachCap {
			ps = append(ps, problem(s.ID, "each.parallel", "each.bad_parallel", fmt.Sprintf("at most %d items run at a time", EachCap)))
		}
		if e.OnFail != "" && e.OnFail != workflows.OnFailStop && e.OnFail != workflows.OnFailContinue {
			ps = append(ps, problem(s.ID, "each.on_fail", "each.bad_on_fail", `on failure is "stop" or "continue"`))
		}
	}
	sp.out = outPorts(sp)
	if a := s.Ask; a != nil {
		if a.IfNoAnswer != "" && a.IfNoAnswer != workflows.IfNoAnswerSkip && a.IfNoAnswer != workflows.IfNoAnswerStop {
			ps = append(ps, problem(s.ID, "ask.if_no_answer", "ask.bad_if_no_answer", `without an answer the step is "skip" or "stop"`))
		}
		if a.Wait < 0 || a.Wait > MaxAskWait {
			ps = append(ps, problem(s.ID, "ask.wait", "ask.bad_wait", fmt.Sprintf("a run waits at most %s for an answer", MaxAskWait)))
		}
		if a.OnRejectOutput != "" && sp.effects.HoldsCalls {
			ps = append(ps, problem(s.ID, "ask.on_reject_output", "ask.reject_output_calls", "this step asks at each call, and a rejected call ends it without outputs: it has no \"If rejected\" output"))
		} else if a.OnRejectOutput != "" {
			if _, clash := fields.Find(sp.kindOut, a.OnRejectOutput); clash || strings.Contains(a.OnRejectOutput, ".") {
				ps = append(ps, problem(s.ID, "ask.on_reject_output", "ask.bad_reject_output", "the \"If rejected\" output needs a name of its own, without dots"))
			}
		}
	}
	return ps
}

// outPorts are the fields that lines can leave a step from.
func outPorts(sp *stepPlan) []fields.Field {
	out := make([]fields.Field, 0, len(sp.kindOut)+1)
	for _, f := range sp.kindOut {
		if sp.each() {
			l := fields.Field{Path: f.Path, Type: fields.List, Label: f.Label, Description: f.Description}
			if f.Type != fields.List {
				l.Items = f.Type
				if f.Type == fields.Record {
					l.Fields = f.Fields
				}
			}
			out = append(out, l)
			continue
		}
		out = append(out, f)
	}
	if a := sp.step.Ask; a != nil && a.OnRejectOutput != "" {
		out = append(out, fields.Field{Path: a.OnRejectOutput, Type: fields.Record})
	}
	return out
}

func checkLinks(p *plan, links []workflows.Link) []Problem {
	var ps []Problem
	seen := map[workflows.Link]bool{}
	feeds := map[[2]string][]int{} // (to, input) -> link indexes
	for i, l := range links {
		from, to := p.steps[l.From], p.steps[l.To]
		switch {
		case from == nil || to == nil:
			ps = append(ps, linkProblem(i, true, "link.unknown_step", "the line joins a step that does not exist"))
			continue
		case l.From == l.To:
			ps = append(ps, linkProblem(i, true, "link.self", "a step cannot lead to itself"))
			continue
		case seen[l]:
			ps = append(ps, linkProblem(i, true, "link.duplicate", "the line is there twice"))
			continue
		}
		seen[l] = true
		to.links = append(to.links, l)
		if l.Field == "" {
			if l.Input != "" {
				ps = append(ps, linkProblem(i, false, "link.then_with_input", `a "then" line carries no data, so it fills no input`))
			}
			continue
		}
		if l.Input == "" {
			ps = append(ps, linkProblem(i, false, "link.no_input", "choose the input the line fills"))
			continue
		}
		if from.cfg == nil || to.cfg == nil {
			continue // the step's own problem says why
		}
		src, ok := fields.Resolve(from.out, l.Field)
		if !ok {
			ps = append(ps, linkProblem(i, false, "link.unknown_field", fmt.Sprintf("the step %q gives no field %q", l.From, l.Field)))
			continue
		}
		dst, ok := fields.Find(to.in, l.Input)
		if !ok || strings.Contains(l.Input, ".") {
			ps = append(ps, linkProblem(i, false, "link.unknown_input", fmt.Sprintf("the step %q takes no input %q", l.To, l.Input)))
			continue
		}
		forEach := to.each() && to.step.Each.Field == l.Input
		if !fits(src, dst, forEach) {
			want := string(dst.Type)
			if forEach {
				want = "a list of " + want
			}
			ps = append(ps, linkProblem(i, false, "link.type", fmt.Sprintf("%q is %s, but %q takes %s", l.Field, typeName(src), l.Input, want)))
			continue
		}
		k := [2]string{l.To, l.Input}
		feeds[k] = append(feeds[k], i)
	}
	// Each way back is read once per line, and a line gets one problem at
	// most: the pairs of lines into one input grow with the square of the
	// lines, and the workflow comes from the person who saves it.
	up := map[string][]workflows.Link{}
	for _, l := range links {
		up[l.To] = append(up[l.To], l)
	}
	ways := map[int]map[string]map[string]bool{}
	wayOf := func(i int) map[string]map[string]bool {
		if r, ok := ways[i]; ok {
			return r
		}
		r := reach(up, links[i])
		ways[i] = r
		return r
	}
	for k, idx := range feeds {
		for b := 1; b < len(idx); b++ {
			for a := 0; a < b; a++ {
				if !exclusive(wayOf(idx[a]), wayOf(idx[b])) {
					ps = append(ps, linkProblem(idx[b], false, "link.input_twice",
						fmt.Sprintf("the input %q of %q already gets a value from another line, and only lines from different paths of one step may meet", k[1], k[0])))
					break
				}
			}
		}
	}
	for _, id := range sortedIDs(p) {
		sp := p.steps[id]
		if !sp.each() || sp.step.Each.Field == "" {
			continue
		}
		if len(feeds[[2]string{id, sp.step.Each.Field}]) == 0 {
			ps = append(ps, problem(id, "each.field", "each.unlinked", fmt.Sprintf("connect a list to the input %q", sp.step.Each.Field)))
		}
	}
	return ps
}

func typeName(f fields.Field) string {
	if f.Type == fields.List && f.Items != "" {
		return "a list of " + string(f.Items)
	}
	return string(f.Type)
}

// fits tells whether a value of src may fill dst. Text takes anything, as
// text (a list or a record as JSON); time takes text, which a time often
// is. A for-each input takes a list of what the step takes for one item.
func fits(src, dst fields.Field, forEach bool) bool {
	if forEach {
		if src.Type == fields.Any {
			return true
		}
		if src.Type != fields.List {
			return false
		}
		if src.Items == "" {
			return true
		}
		return accepts(dst.Type, src.Items)
	}
	if src.Type == fields.List && dst.Type == fields.List && src.Items != "" && dst.Items != "" {
		return accepts(dst.Items, src.Items)
	}
	return accepts(dst.Type, src.Type)
}

func accepts(dst, src fields.Type) bool {
	switch {
	case dst == src, dst == fields.Text, dst == fields.Any, src == fields.Any:
		return true
	case dst == fields.Time:
		return src == fields.Text
	}
	return false
}

// exclusive tells whether two lines into one input can never both carry a
// value: going back from each, they leave one step through different out
// fields, and neither passes through the other's field. Which fields of a
// step are exclusive is the kind's business (a Paths step takes one path);
// a run where both carry a value fails the step.
func exclusive(ra, rb map[string]map[string]bool) bool {
	for step, fa := range ra {
		fb, ok := rb[step]
		if !ok {
			continue
		}
		onlyA, onlyB := false, false
		for f := range fa {
			if f != "" && !fb[f] {
				onlyA = true
			}
		}
		for f := range fb {
			if f != "" && !fa[f] {
				onlyB = true
			}
		}
		if onlyA && onlyB {
			return true
		}
	}
	return false
}

// reach maps each step that a line comes from, on any way back from l, to
// the out fields those lines leave it by ("" for a "then" line).
func reach(up map[string][]workflows.Link, l workflows.Link) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	var walk func(l workflows.Link)
	walk = func(l workflows.Link) {
		fs := out[l.From]
		if fs == nil {
			fs = map[string]bool{}
			out[l.From] = fs
		}
		if fs[l.Field] {
			return
		}
		fs[l.Field] = true
		for _, u := range up[l.From] {
			walk(u)
		}
	}
	walk(l)
	return out
}

// topoOrder sorts the steps so every line goes forward. It returns false
// when the lines make a loop.
func topoOrder(p *plan, links []workflows.Link) ([]string, bool) {
	indeg := map[string]int{}
	next := map[string][]string{}
	for _, l := range links {
		indeg[l.To]++
		next[l.From] = append(next[l.From], l.To)
	}
	less := func(a, b string) bool {
		sa, sb := p.steps[a], p.steps[b]
		if sa.step.Pos.X != sb.step.Pos.X {
			return sa.step.Pos.X < sb.step.Pos.X
		}
		if sa.step.Pos.Y != sb.step.Pos.Y {
			return sa.step.Pos.Y < sb.step.Pos.Y
		}
		return sa.idx < sb.idx
	}
	var ready []string
	for id := range p.steps {
		if indeg[id] == 0 {
			ready = append(ready, id)
		}
	}
	var order []string
	for len(ready) > 0 {
		sort.Slice(ready, func(i, j int) bool { return less(ready[i], ready[j]) })
		id := ready[0]
		ready = ready[1:]
		order = append(order, id)
		for _, n := range next[id] {
			indeg[n]--
			if indeg[n] == 0 {
				ready = append(ready, n)
			}
		}
	}
	return order, len(order) == len(p.steps)
}

func checkLimits(w workflows.Workflow) []Problem {
	var ps []Problem
	l := w.Limits
	add := func(field, code, msg string) {
		ps = append(ps, Problem{Problem: node.Problem{Field: field, Code: code, Message: msg}})
	}
	if l.RunTimeout < 0 || l.RunTimeout > MaxRunTimeout {
		add("limits.run_timeout", "limits.bad_run_timeout", fmt.Sprintf("a run takes at most %s", MaxRunTimeout))
	}
	if l.MaxStepsPerRun < 0 || l.MaxStepsPerRun > MaxStepsPerRunLimit {
		add("limits.max_steps_per_run", "limits.bad_max_steps", fmt.Sprintf("a run has at most %d steps", MaxStepsPerRunLimit))
	}
	if l.MaxParallel < 0 || l.MaxParallel > MaxParallelLimit {
		add("limits.max_parallel", "limits.bad_max_parallel", fmt.Sprintf("at most %d steps run at a time", MaxParallelLimit))
	}
	if !validKeep(w.KeepDetails) {
		add("keep_details", "workflow.bad_keep_details", "keep the run details for 0 (don't keep), 24 hours, 7 days or 30 days")
	}
	return ps
}

func validKeep(d time.Duration) bool {
	for _, k := range KeepChoices {
		if d == k {
			return true
		}
	}
	return false
}
