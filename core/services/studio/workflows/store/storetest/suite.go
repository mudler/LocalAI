// Package storetest checks a workflows store.Store.
//
// RunStoreSuite is the contract: every Store passes it. For tests that need
// no database, store.NewJSON("") is a Store in memory.
package storetest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// NewStore returns an empty Store for one spec. It registers its own
// cleanup with DeferCleanup.
type NewStore func() store.Store

// Option tunes RunStoreSuite.
type Option func(res *time.Duration)

// WithResolution says that the backend keeps times to d only (PostgreSQL:
// a microsecond).
func WithResolution(d time.Duration) Option { return func(res *time.Duration) { *res = d } }

var base = time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)

func sample(id, owner, name string) workflows.Workflow {
	return workflows.Workflow{
		ID: id, Owner: owner, Name: name, Description: "Sort the mail.", ProjectID: "p1",
		Start: workflows.Start{TriggerID: "t-" + id},
		Steps: []workflows.Step{
			{ID: "s1", Kind: "paths", Title: "Which mail?", Pos: workflows.Pos{X: 10, Y: 20.5}, ConfigVersion: 1,
				Config:    json.RawMessage(`{"paths":[{"id":"billing","when":[{"path":"message.subject","op":"contains","value":"invoice"}]}]}`),
				TimeLimit: time.Minute, Retry: workflows.Retry{Attempts: 2, Backoff: 5 * time.Second}},
			{ID: "s2", Kind: "inbox", ConfigVersion: 1, Config: json.RawMessage(`{"title":"An invoice from {who}"}`),
				Each: &workflows.Each{Field: "who", Cap: 50, Parallel: 2, OnFail: workflows.OnFailContinue},
				Ask:  &workflows.Ask{Who: []string{"u1"}, Wait: 4 * time.Hour, IfNoAnswer: workflows.IfNoAnswerStop, Message: "OK?", CanEdit: true, OnRejectOutput: "rejected"}},
		},
		Links:       []workflows.Link{{From: "s1", Field: "billing", To: "s2", Input: "who"}, {From: "s1", To: "s2"}},
		Limits:      workflows.Limits{RunTimeout: time.Hour, MaxStepsPerRun: 20, MaxParallel: 4},
		Acts:        []string{"act.send"},
		KeepDetails: 24 * time.Hour,
		Created:     base, Updated: base,
	}
}

// RunStoreSuite checks every method of a Store. Call it inside a Describe.
func RunStoreSuite(newStore NewStore, opts ...Option) {
	ctx := context.Background()
	res := time.Nanosecond
	for _, o := range opts {
		o(&res)
	}
	at := func(d time.Duration) time.Time { return base.Add(d).Truncate(res) }

	Describe("workflows", func() {
		It("saves a new workflow as version 1 and reads it back", func() {
			s := newStore()
			w := sample("w1", "u1", "Mail")
			w.Enabled = true
			got, err := s.SaveWorkflow(ctx, w)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Version).To(Equal(1))
			read, err := s.GetWorkflow(ctx, "w1")
			Expect(err).NotTo(HaveOccurred())
			want := w
			want.Version = 1
			Expect(read).To(Equal(want))
		})
		It("raises the version only from the version the caller read", func() {
			s := newStore()
			w, err := s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			Expect(err).NotTo(HaveOccurred())
			w.Name = "Mail v2"
			w2, err := s.SaveWorkflow(ctx, w)
			Expect(err).NotTo(HaveOccurred())
			Expect(w2.Version).To(Equal(2))
			w.Name = "stale"
			_, err = s.SaveWorkflow(ctx, w) // still version 1
			Expect(err).To(MatchError(store.ErrConflict))
			fresh := sample("w1", "u1", "again")
			_, err = s.SaveWorkflow(ctx, fresh) // a new workflow with a taken id
			Expect(err).To(MatchError(store.ErrConflict))
			ghost := sample("w9", "u1", "ghost")
			ghost.Version = 3
			_, err = s.SaveWorkflow(ctx, ghost)
			Expect(err).To(MatchError(store.ErrConflict))
			cur, _ := s.GetWorkflow(ctx, "w1")
			Expect(cur.Name).To(Equal("Mail v2"))
		})
		It("saves once for concurrent writers of the same version", func() {
			s := newStore()
			w, err := s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			Expect(err).NotTo(HaveOccurred())
			var wg sync.WaitGroup
			var won atomic.Int32
			for i := range 8 {
				wg.Add(1)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					c := w
					c.Name = fmt.Sprintf("writer %d", i)
					if _, err := s.SaveWorkflow(ctx, c); err == nil {
						won.Add(1)
					} else {
						Expect(err).To(MatchError(store.ErrConflict))
					}
				}()
			}
			wg.Wait()
			Expect(won.Load()).To(Equal(int32(1)))
		})
		It("keeps every version for the runs that started with it", func() {
			s := newStore()
			w, _ := s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			w.Steps = w.Steps[:1]
			w.Links = nil
			_, err := s.SaveWorkflow(ctx, w)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.SetEnabled(ctx, "w1", true)).To(Succeed())
			v1, err := s.WorkflowVersion(ctx, "w1", 1)
			Expect(err).NotTo(HaveOccurred())
			Expect(v1.Steps).To(HaveLen(2))
			Expect(v1.Enabled).To(BeTrue(), "Enabled is the current one")
			v2, _ := s.WorkflowVersion(ctx, "w1", 2)
			Expect(v2.Steps).To(HaveLen(1))
			_, err = s.WorkflowVersion(ctx, "w1", 3)
			Expect(err).To(MatchError(store.ErrNotFound))
			_, err = s.WorkflowVersion(ctx, "nope", 1)
			Expect(err).To(MatchError(store.ErrNotFound))
		})
		It("turns a workflow on and off without a version, and keeps it across saves", func() {
			s := newStore()
			w, _ := s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			Expect(s.SetEnabled(ctx, "w1", true)).To(Succeed())
			Expect(s.SetEnabled(ctx, "w1", true)).To(Succeed())
			got, _ := s.GetWorkflow(ctx, "w1")
			Expect(got.Enabled).To(BeTrue())
			Expect(got.Version).To(Equal(1))
			w.Enabled = false // a save does not turn it off
			w, _ = s.SaveWorkflow(ctx, w)
			Expect(w.Enabled).To(BeTrue())
			got, _ = s.GetWorkflow(ctx, "w1")
			Expect(got.Enabled).To(BeTrue())
			Expect(s.SetEnabled(ctx, "nope", true)).To(MatchError(store.ErrNotFound))
		})
		It("lists by owner, name and id", func() {
			s := newStore()
			for _, w := range []workflows.Workflow{sample("b", "u2", "Zed"), sample("c", "u1", "Mail"), sample("a", "u1", "Mail"), sample("d", "u1", "Alpha")} {
				_, err := s.SaveWorkflow(ctx, w)
				Expect(err).NotTo(HaveOccurred())
			}
			ids := func(ws []workflows.Workflow) []string {
				out := []string{}
				for _, w := range ws {
					out = append(out, w.ID)
				}
				return out
			}
			mine, err := s.ListWorkflows(ctx, "u1")
			Expect(err).NotTo(HaveOccurred())
			Expect(ids(mine)).To(Equal([]string{"d", "a", "c"}))
			all, err := s.AllWorkflows(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(ids(all)).To(Equal([]string{"d", "a", "c", "b"}))
			none, err := s.ListWorkflows(ctx, "u9")
			Expect(err).NotTo(HaveOccurred())
			Expect(none).To(BeEmpty())
		})
		It("gives the caller a copy", func() {
			s := newStore()
			w, _ := s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			w.Steps[0].Title = "changed by the caller"
			w.Steps[0].Config[2] = 'X'
			got, _ := s.GetWorkflow(ctx, "w1")
			Expect(got.Steps[0].Title).To(Equal("Which mail?"))
			Expect(got.Steps[0].Config).To(MatchJSON(sample("w1", "u1", "Mail").Steps[0].Config))
		})
		It("deletes a workflow with its versions and runs, and leaves the others", func() {
			s := newStore()
			_, _ = s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			_, _ = s.SaveWorkflow(ctx, sample("w2", "u1", "Other"))
			fill(ctx, s, "r1", "w1")
			fill(ctx, s, "r2", "w2")
			Expect(s.DeleteWorkflow(ctx, "w1")).To(Succeed())
			Expect(s.DeleteWorkflow(ctx, "w1")).To(Succeed(), "deleting twice is no error")
			_, err := s.GetWorkflow(ctx, "w1")
			Expect(err).To(MatchError(store.ErrNotFound))
			_, err = s.WorkflowVersion(ctx, "w1", 1)
			Expect(err).To(MatchError(store.ErrNotFound))
			expectGone(ctx, s, "r1")
			expectKept(ctx, s, "r2")
			again, err := s.SaveWorkflow(ctx, sample("w1", "u1", "Mail"))
			Expect(err).NotTo(HaveOccurred(), "the id is free again")
			Expect(again.Version).To(Equal(1))
		})
	})

	Describe("runs", func() {
		run := func(id, wf string, st workflows.Status, created time.Time) workflows.Run {
			return workflows.Run{ID: id, WorkflowID: wf, Version: 1, Owner: "u1", TriggerRunID: "tr-" + id, Status: st,
				StartedBy: "u1", Trace: "trace-1", Hops: 2, Created: created}
		}
		It("creates, reads and updates a run", func() {
			s := newStore()
			r := run("r1", "w1", workflows.StatusQueued, at(0))
			Expect(s.CreateRun(ctx, r)).To(Succeed())
			Expect(s.CreateRun(ctx, r)).To(MatchError(store.ErrDuplicate))
			got, err := s.GetRun(ctx, "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(r))
			r.Status, r.Error, r.Started, r.Ended = workflows.StatusFailed, "boom", at(time.Second), at(time.Minute)
			r.Owner = "changed" // UpdateRun leaves the rest
			Expect(s.UpdateRun(ctx, r)).To(Succeed())
			got, _ = s.GetRun(ctx, "r1")
			Expect(got.Status).To(Equal(workflows.StatusFailed))
			Expect(got.Error).To(Equal("boom"))
			Expect(got.Started).To(Equal(at(time.Second)))
			Expect(got.Ended).To(Equal(at(time.Minute)))
			Expect(got.Owner).To(Equal("u1"))
			Expect(s.UpdateRun(ctx, run("nope", "w1", workflows.StatusDone, base))).To(MatchError(store.ErrNotFound))
		})
		It("never changes a run that has finished", func() {
			s := newStore()
			r := run("r1", "w1", workflows.StatusRunning, at(0))
			Expect(s.CreateRun(ctx, r)).To(Succeed())
			r.Status, r.Error = workflows.StatusStopped, "stopped by the user"
			Expect(s.UpdateRun(ctx, r)).To(Succeed())
			late := run("r1", "w1", workflows.StatusDone, at(0))
			Expect(s.UpdateRun(ctx, late)).To(MatchError(store.ErrFinished))
			got, err := s.GetRun(ctx, "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Status).To(Equal(workflows.StatusStopped))
			Expect(got.Error).To(Equal("stopped by the user"))
			_, err = s.GetRun(ctx, "nope")
			Expect(err).To(MatchError(store.ErrNotFound))
		})
		It("lists the runs of a workflow newest first, and finds runs by status oldest first", func() {
			s := newStore()
			Expect(s.CreateRun(ctx, run("r1", "w1", workflows.StatusRunning, at(0)))).To(Succeed())
			Expect(s.CreateRun(ctx, run("r2", "w2", workflows.StatusWaiting, at(0)))).To(Succeed())
			Expect(s.CreateRun(ctx, run("r3", "w1", workflows.StatusDone, at(0)))).To(Succeed())
			Expect(s.CreateRun(ctx, run("r4", "w1", workflows.StatusWaiting, at(0)))).To(Succeed())
			got, err := s.ListRuns(ctx, "w1", 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(runIDs(got)).To(Equal([]string{"r4", "r3", "r1"}))
			got, _ = s.ListRuns(ctx, "w1", 2)
			Expect(runIDs(got)).To(Equal([]string{"r4", "r3"}))
			got, err = s.RunsWithStatus(ctx, workflows.StatusRunning, workflows.StatusWaiting)
			Expect(err).NotTo(HaveOccurred())
			Expect(runIDs(got)).To(Equal([]string{"r1", "r2", "r4"}))
			got, _ = s.RunsWithStatus(ctx)
			Expect(got).To(BeEmpty())
		})
		It("prunes finished runs beyond a count and an age, with their records", func() {
			s := newStore()
			for i, st := range []workflows.Status{workflows.StatusDone, workflows.StatusFailed, workflows.StatusRunning, workflows.StatusStopped, workflows.StatusSkipped} {
				id := fmt.Sprintf("r%d", i+1)
				Expect(s.CreateRun(ctx, run(id, "w1", st, at(time.Duration(i)*time.Hour)))).To(Succeed())
				fillRecords(ctx, s, id)
			}
			Expect(s.CreateRun(ctx, run("other", "w2", workflows.StatusDone, at(0)))).To(Succeed())
			n, err := s.PruneRuns(ctx, "w1", 3, time.Time{})
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(Equal(1))
			expectGone(ctx, s, "r1")
			expectKept(ctx, s, "r2")
			n, err = s.PruneRuns(ctx, "w1", 0, at(4*time.Hour))
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(Equal(2), "r2 and r4 are older; r3 is running")
			got, _ := s.ListRuns(ctx, "w1", 0)
			Expect(runIDs(got)).To(Equal([]string{"r5", "r3"}))
			_, err = s.GetRun(ctx, "other")
			Expect(err).NotTo(HaveOccurred())
			n, _ = s.PruneRuns(ctx, "w1", 0, time.Time{})
			Expect(n).To(BeZero(), "no limits remove nothing")
		})
	})

	Describe("run details", func() {
		It("keeps the input, privacy, skip and items of runs and step runs", func() {
			s := newStore()
			r := workflows.Run{ID: "r1", WorkflowID: "w1", Version: 1, Owner: "u1", Status: workflows.StatusRunning,
				Input: json.RawMessage(`{"subject":"hi"}`), Privacy: "memory-off", Created: at(0)}
			Expect(s.CreateRun(ctx, r)).To(Succeed())
			got, err := s.GetRun(ctx, "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Input).To(MatchJSON(`{"subject":"hi"}`))
			Expect(got.Privacy).To(Equal("memory-off"))
			sr := workflows.StepRun{RunID: "r1", StepID: "s1", Item: workflows.StepRecord, Status: workflows.StatusRunning, Items: 3}
			ok, err := s.ClaimStep(ctx, sr)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			sr.Status, sr.Skip = workflows.StatusDone, []string{"a", "b"}
			Expect(s.UpdateStep(ctx, sr)).To(Succeed())
			steps, _ := s.StepRuns(ctx, "r1")
			Expect(steps).To(HaveLen(1))
			Expect(steps[0].Item).To(Equal(workflows.StepRecord))
			Expect(steps[0].Items).To(Equal(3))
			Expect(steps[0].Skip).To(Equal([]string{"a", "b"}))
		})
		It("clears the content of finished runs that ended before a time, and keeps their metadata", func() {
			s := newStore()
			mk := func(id string, st workflows.Status, ended time.Time) {
				Expect(s.CreateRun(ctx, workflows.Run{ID: id, WorkflowID: "w1", Version: 1, Owner: "u1", Status: st,
					Input: json.RawMessage(`{"secret":"x"}`), Created: at(0), Ended: ended})).To(Succeed())
				ok, err := s.ClaimStep(ctx, workflows.StepRun{RunID: id, StepID: "s1", Attempt: 1, Status: st,
					Input: json.RawMessage(`{"a":1}`), Output: json.RawMessage(`{"b":2}`), Skip: []string{"c"}, Error: "why", Ended: ended})
				Expect(err).NotTo(HaveOccurred())
				Expect(ok).To(BeTrue())
				_, err = s.AppendEvent(ctx, workflows.RunEvent{RunID: id, TS: at(0), Type: "step_done", Data: json.RawMessage(`{"n":1}`)})
				Expect(err).NotTo(HaveOccurred())
				Expect(s.CreateApproval(ctx, workflows.Approval{ID: "ap-" + id, Owner: "u1", RunID: id, StepID: "s1", Kind: workflows.ApprovalStep,
					Payload: json.RawMessage(`{"to":"sam"}`), Created: at(0)})).To(Succeed())
			}
			mk("old", workflows.StatusDone, at(time.Hour))
			mk("new", workflows.StatusFailed, at(3*time.Hour))
			mk("live", workflows.StatusRunning, time.Time{})
			n, err := s.ClearDetails(ctx, "w1", at(2*time.Hour))
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(Equal(3), "the run, its step run and its approval")
			old, _ := s.GetRun(ctx, "old")
			Expect(old.Input).To(BeEmpty())
			Expect(old.Status).To(Equal(workflows.StatusDone))
			steps, _ := s.StepRuns(ctx, "old")
			Expect(steps[0].Input).To(BeEmpty())
			Expect(steps[0].Output).To(BeEmpty())
			Expect(steps[0].Skip).To(Equal([]string{"c"}))
			Expect(steps[0].Error).To(Equal("why"))
			ap, _ := s.GetApproval(ctx, "ap-old")
			Expect(ap.Payload).To(BeEmpty())
			events, _ := s.Events(ctx, "old", 0, 0)
			Expect(events).To(HaveLen(1))
			for _, id := range []string{"new", "live"} {
				r, _ := s.GetRun(ctx, id)
				Expect(r.Input).NotTo(BeEmpty(), id)
				steps, _ := s.StepRuns(ctx, id)
				Expect(steps[0].Output).NotTo(BeEmpty(), id)
			}
			n, err = s.ClearDetails(ctx, "w1", at(2*time.Hour))
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(BeZero())
			n, _ = s.ClearDetails(ctx, "w2", at(24*time.Hour))
			Expect(n).To(BeZero(), "another workflow")
		})
	})

	Describe("step runs", func() {
		It("claims a step run once and updates it", func() {
			s := newStore()
			sr := workflows.StepRun{RunID: "r1", StepID: "s1", Item: 0, Attempt: 1, Status: workflows.StatusRunning,
				Input: json.RawMessage(`{"who":"sam"}`), IdemKey: "wf:r1:s1:0", Started: at(0)}
			ok, err := s.ClaimStep(ctx, sr)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			ok, err = s.ClaimStep(ctx, sr)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())
			next := sr
			next.Attempt = 2
			ok, _ = s.ClaimStep(ctx, next)
			Expect(ok).To(BeTrue(), "another attempt is another claim")
			sr.Status, sr.Output, sr.Tokens, sr.ChatID, sr.Ended = workflows.StatusDone, json.RawMessage(`{"answer":"ok"}`), 42, "chat-1", at(time.Minute)
			Expect(s.UpdateStep(ctx, sr)).To(Succeed())
			got, err := s.StepRuns(ctx, "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(2))
			Expect(got[0].Status).To(Equal(workflows.StatusDone))
			Expect(got[0].Output).To(MatchJSON(`{"answer":"ok"}`))
			Expect(got[0].Input).To(MatchJSON(`{"who":"sam"}`))
			Expect(got[0].Tokens).To(Equal(42))
			Expect(got[0].ChatID).To(Equal("chat-1"))
			Expect(got[0].Ended).To(Equal(at(time.Minute)))
			Expect(got[1].Attempt).To(Equal(2))
			missing := sr
			missing.StepID = "nope"
			Expect(s.UpdateStep(ctx, missing)).To(MatchError(store.ErrNotFound))
		})
		It("claims once for concurrent callers", func() {
			s := newStore()
			var wg sync.WaitGroup
			var won atomic.Int32
			for range 8 {
				wg.Add(1)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					ok, err := s.ClaimStep(ctx, workflows.StepRun{RunID: "r1", StepID: "s1", Item: 3, Attempt: 1, Status: workflows.StatusRunning})
					Expect(err).NotTo(HaveOccurred())
					if ok {
						won.Add(1)
					}
				}()
			}
			wg.Wait()
			Expect(won.Load()).To(Equal(int32(1)))
		})
		It("keeps the wait and the deadline of a step run", func() {
			s := newStore()
			wait := func(step string, deadline time.Time) {
				ok, err := s.ClaimStep(ctx, workflows.StepRun{RunID: "r1", StepID: step, Attempt: 1, Status: workflows.StatusWaiting,
					Wait: json.RawMessage(`{"reason":"approval"}`), Deadline: deadline})
				Expect(err).NotTo(HaveOccurred())
				Expect(ok).To(BeTrue())
			}
			wait("early", at(time.Hour))
			wait("forever", time.Time{})
			got, err := s.StepRuns(ctx, "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(2))
			Expect(got[0].Wait).To(MatchJSON(`{"reason":"approval"}`))
			Expect(got[0].Deadline).To(Equal(at(time.Hour)))
			Expect(got[1].Deadline.IsZero()).To(BeTrue())
		})
	})

	Describe("events", func() {
		It("numbers events in order and replays a run after a seq", func() {
			s := newStore()
			var seqs []int64
			for i := range 4 {
				run := "r1"
				if i == 1 {
					run = "r2"
				}
				e, err := s.AppendEvent(ctx, workflows.RunEvent{RunID: run, TS: at(time.Duration(i) * time.Second), Type: "step_started",
					StepID: "s1", Data: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i))})
				Expect(err).NotTo(HaveOccurred())
				seqs = append(seqs, e.Seq)
			}
			Expect(seqs[1]).To(BeNumerically(">", seqs[0]))
			Expect(seqs[2]).To(BeNumerically(">", seqs[1]))
			Expect(seqs[3]).To(BeNumerically(">", seqs[2]))
			got, err := s.Events(ctx, "r1", 0, 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(HaveLen(3))
			Expect(got[0].Data).To(MatchJSON(`{"i":0}`))
			Expect(got[0].TS).To(Equal(at(0)))
			Expect(got[0].Type).To(Equal("step_started"))
			got, _ = s.Events(ctx, "r1", seqs[0], 0)
			Expect(got).To(HaveLen(2))
			Expect(got[0].Seq).To(Equal(seqs[2]))
			got, _ = s.Events(ctx, "r1", 0, 1)
			Expect(got).To(HaveLen(1))
			Expect(got[0].Seq).To(Equal(seqs[0]))
		})
		It("gives distinct seqs to concurrent appends", func() {
			s := newStore()
			var wg sync.WaitGroup
			var mu sync.Mutex
			seen := map[int64]bool{}
			for range 8 {
				wg.Add(1)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					e, err := s.AppendEvent(ctx, workflows.RunEvent{RunID: "r1", TS: at(0), Type: "x"})
					Expect(err).NotTo(HaveOccurred())
					mu.Lock()
					seen[e.Seq] = true
					mu.Unlock()
				}()
			}
			wg.Wait()
			Expect(seen).To(HaveLen(8))
		})
	})

	Describe("approvals", func() {
		approval := func(id, owner string, created time.Time) workflows.Approval {
			return workflows.Approval{ID: id, Owner: owner, RunID: "r1", StepID: "s2", Item: 1, Kind: workflows.ApprovalStep,
				Payload: json.RawMessage(`{"to":"sam"}`), Expires: created.Add(4 * time.Hour), Created: created}
		}
		It("stores an approval and lists the pending ones of an owner, oldest first", func() {
			s := newStore()
			a := approval("a1", "u1", at(time.Hour))
			Expect(s.CreateApproval(ctx, a)).To(Succeed())
			Expect(s.CreateApproval(ctx, a)).To(MatchError(store.ErrDuplicate))
			Expect(s.CreateApproval(ctx, approval("a0", "u1", at(0)))).To(Succeed())
			Expect(s.CreateApproval(ctx, approval("a2", "u2", at(0)))).To(Succeed())
			got, err := s.GetApproval(ctx, "a1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(a))
			pending, err := s.PendingApprovals(ctx, "u1")
			Expect(err).NotTo(HaveOccurred())
			Expect(pending).To(HaveLen(2))
			Expect(pending[0].ID).To(Equal("a0"))
			Expect(pending[1].ID).To(Equal("a1"))
			_, err = s.GetApproval(ctx, "nope")
			Expect(err).To(MatchError(store.ErrNotFound))
		})
		It("takes the first answer only, also for concurrent answers", func() {
			s := newStore()
			Expect(s.CreateApproval(ctx, approval("a1", "u1", at(0)))).To(Succeed())
			var wg sync.WaitGroup
			var won atomic.Int32
			for i := range 8 {
				wg.Add(1)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					ok, err := s.AnswerApproval(ctx, "a1", workflows.AnswerApproved, fmt.Sprintf("user-%d", i), json.RawMessage(`{"to":"ana"}`), at(time.Minute))
					Expect(err).NotTo(HaveOccurred())
					if ok {
						won.Add(1)
					}
				}()
			}
			wg.Wait()
			Expect(won.Load()).To(Equal(int32(1)))
			got, _ := s.GetApproval(ctx, "a1")
			Expect(got.Answer).To(Equal(workflows.AnswerApproved))
			Expect(got.AnsweredBy).To(HavePrefix("user-"))
			Expect(got.Edited).To(MatchJSON(`{"to":"ana"}`))
			Expect(got.AnsweredAt).To(Equal(at(time.Minute)))
			ok, err := s.AnswerApproval(ctx, "a1", workflows.AnswerRejected, "late", nil, at(time.Hour))
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())
			ok, err = s.AnswerApproval(ctx, "nope", workflows.AnswerRejected, "u1", nil, at(0))
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())
			pending, _ := s.PendingApprovals(ctx, "u1")
			Expect(pending).To(BeEmpty())
		})
		It("lists the approvals of a run and moves a stage once", func() {
			s := newStore()
			Expect(s.CreateApproval(ctx, approval("a1", "u1", at(time.Minute)))).To(Succeed())
			Expect(s.CreateApproval(ctx, approval("a0", "u2", at(0)))).To(Succeed())
			other := approval("b1", "u1", at(0))
			other.RunID = "r2"
			Expect(s.CreateApproval(ctx, other)).To(Succeed())
			ok, err := s.AnswerApproval(ctx, "a1", workflows.AnswerApproved, "u1", nil, at(time.Hour))
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
			list, err := s.RunApprovals(ctx, "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(2))
			Expect(list[0].ID).To(Equal("a0"))
			Expect(list[1].Answer).To(Equal(workflows.AnswerApproved), "answered ones too")

			var wg sync.WaitGroup
			var won atomic.Int32
			for range 8 {
				wg.Add(1)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					ok, err := s.AdvanceApproval(ctx, "a1", "", "used")
					Expect(err).NotTo(HaveOccurred())
					if ok {
						won.Add(1)
					}
				}()
			}
			wg.Wait()
			Expect(won.Load()).To(Equal(int32(1)))
			got, _ := s.GetApproval(ctx, "a1")
			Expect(got.Stage).To(Equal("used"))
			ok, err = s.AdvanceApproval(ctx, "nope", "", "used")
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())
		})
	})
}

func runIDs(rs []workflows.Run) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

// fill creates a finished run of the workflow with a step run, an event and
// an approval.
func fill(ctx context.Context, s store.Store, runID, wf string) {
	Expect(s.CreateRun(ctx, workflows.Run{ID: runID, WorkflowID: wf, Version: 1, Owner: "u1", Status: workflows.StatusDone, Created: base})).To(Succeed())
	fillRecords(ctx, s, runID)
}

func fillRecords(ctx context.Context, s store.Store, runID string) {
	ok, err := s.ClaimStep(ctx, workflows.StepRun{RunID: runID, StepID: "s1", Attempt: 1, Status: workflows.StatusDone})
	Expect(err).NotTo(HaveOccurred())
	Expect(ok).To(BeTrue())
	_, err = s.AppendEvent(ctx, workflows.RunEvent{RunID: runID, TS: base, Type: "run_ended"})
	Expect(err).NotTo(HaveOccurred())
	Expect(s.CreateApproval(ctx, workflows.Approval{ID: "ap-" + runID, Owner: "u1", RunID: runID, StepID: "s1", Kind: workflows.ApprovalStep, Created: base})).To(Succeed())
}

func expectGone(ctx context.Context, s store.Store, runID string) {
	_, err := s.GetRun(ctx, runID)
	Expect(err).To(MatchError(store.ErrNotFound), runID)
	steps, _ := s.StepRuns(ctx, runID)
	Expect(steps).To(BeEmpty(), runID)
	events, _ := s.Events(ctx, runID, 0, 0)
	Expect(events).To(BeEmpty(), runID)
	_, err = s.GetApproval(ctx, "ap-"+runID)
	Expect(err).To(MatchError(store.ErrNotFound), runID)
}

func expectKept(ctx context.Context, s store.Store, runID string) {
	_, err := s.GetRun(ctx, runID)
	Expect(err).NotTo(HaveOccurred(), runID)
	steps, _ := s.StepRuns(ctx, runID)
	Expect(steps).To(HaveLen(1), runID)
	events, _ := s.Events(ctx, runID, 0, 0)
	Expect(events).To(HaveLen(1), runID)
	_, err = s.GetApproval(ctx, "ap-"+runID)
	Expect(err).NotTo(HaveOccurred(), runID)
}
