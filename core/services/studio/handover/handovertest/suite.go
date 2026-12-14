// Package handovertest checks a handover.Store against the contract of the
// package.
package handovertest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/handover"
)

// NewStore returns an empty Store for one spec. It registers its own cleanup.
type NewStore func() handover.Store

var base = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

var route = handover.Route{Binding: "b1", Chat: "11"}

// job is a running job of owner u1. Jobs with a later ID are newer.
func job(id string, r handover.Route, code string) handover.Job {
	return handover.Job{ID: id, Owner: "u1", ParentChat: "parent", WorkerChat: "worker-" + id,
		Route: r, Code: code, State: handover.StateRunning,
		Created: base.Add(time.Duration(id[0]) * time.Second), Updated: base}
}

func ids(jobs []handover.Job) []string {
	out := []string{}
	for _, j := range jobs {
		out = append(out, j.ID)
	}
	return out
}

func setState(s handover.Store, id string, state handover.State) {
	_, err := s.Update(context.Background(), id, func(j *handover.Job) error {
		j.State = state
		return nil
	})
	Expect(err).NotTo(HaveOccurred())
}

// RunStoreSuite registers the specs of the Store contract.
func RunStoreSuite(newStore NewStore) {
	var (
		s   handover.Store
		ctx context.Context
	)
	BeforeEach(func() {
		s = newStore()
		ctx = context.Background()
	})

	It("prunes the old jobs that are over and owe no notice", func() {
		add := func(id string, state handover.State, ended time.Time, sent bool) {
			j := job(id, route, "")
			j.State, j.Ended = state, ended
			n := handover.Notice{ID: "n", Kind: "done"}
			if sent {
				n.Sent = base
			}
			j.Notices = []handover.Notice{n}
			Expect(s.Add(ctx, j, 9)).To(Succeed())
		}
		cut := base.Add(24 * time.Hour)
		add("a", handover.StateDone, base, true)
		add("b", handover.StateDone, base, false)
		add("c", handover.StateDone, cut.Add(time.Hour), true)
		add("d", handover.StateRunning, time.Time{}, true)
		add("e", handover.StateFailed, time.Time{}, true)
		Expect(s.Prune(ctx, cut)).To(Succeed())
		left, err := s.ListRoute(ctx, "u1", route)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(left)).To(Equal([]string{"b", "c", "d", "e"}))
	})

	It("adds a job and reads every field back", func() {
		j := job("a", handover.Route{Binding: "b1", Chat: "11", Thread: "7"}, "k3")
		j.BotAgentID, j.AgentID, j.AgentName, j.Task = "bot", "ag", "Coder", "build it"
		j.Sender = handover.Sender{ID: "42", Username: "ann", Roles: []string{"admin"}, Direct: true}
		j.Grant = json.RawMessage(`{"binding":"b1","caps":["tools.write"]}`)
		j.Input, j.InputAfter, j.Resumes = "go on", 12, 2
		j.Requests = []handover.Request{{Code: "q1", Kind: "approval", Text: "send?", Proposal: "p1", Digest: "d1",
			Status: "answered", Answer: "yes", Asked: base, Expires: base.Add(time.Hour), Claimed: base.Add(time.Minute)}}
		j.Notices = []handover.Notice{{ID: "n1", Kind: "question", Request: "q1", Claimed: base, Sent: base.Add(time.Second)}}
		j.Messages = []handover.Posted{{ID: "m1", Request: "q1"}}
		j.Files = []string{"out/report.pdf"}
		j.Result, j.Reason, j.Ended = "done", "why", base.Add(time.Hour)
		Expect(s.Add(ctx, j, 1)).To(Succeed())

		got, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(j))
	})

	It("does not add the same ID twice", func() {
		Expect(s.Add(ctx, job("a", route, ""), 4)).To(Succeed())
		other := job("a", route, "")
		other.Task = "other"
		Expect(s.Add(ctx, other, 4)).NotTo(Succeed())
		got, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Task).To(BeEmpty())
	})

	It("limits the unfinished jobs of one route", func() {
		Expect(s.Add(ctx, job("a", route, ""), 2)).To(Succeed())
		Expect(s.Add(ctx, job("b", route, ""), 2)).To(Succeed())
		Expect(s.Add(ctx, job("c", route, ""), 2)).To(MatchError(handover.ErrLimit))
		_, err := s.Get(ctx, "c")
		Expect(err).To(MatchError(handover.ErrNotFound))

		// Waiting is not finished.
		setState(s, "a", handover.StateWaitingAnswer)
		Expect(s.Add(ctx, job("c", route, ""), 2)).To(MatchError(handover.ErrLimit))

		// A new parent chat on the same route shares the count.
		other := job("c", route, "")
		other.ParentChat = "parent-2"
		Expect(s.Add(ctx, other, 2)).To(MatchError(handover.ErrLimit))

		// Another route has its own count.
		Expect(s.Add(ctx, job("d", handover.Route{Binding: "b1", Chat: "11", Thread: "7"}, ""), 2)).To(Succeed())

		// A final job frees a place.
		setState(s, "a", handover.StateDone)
		Expect(s.Add(ctx, job("c", route, ""), 2)).To(Succeed())
	})

	It("limits web jobs by their parent chat", func() {
		web := handover.Route{}
		Expect(s.Add(ctx, job("a", web, ""), 1)).To(Succeed())
		Expect(s.Add(ctx, job("b", web, ""), 1)).To(MatchError(handover.ErrLimit))
		other := job("b", web, "")
		other.ParentChat = "parent-2"
		Expect(s.Add(ctx, other, 1)).To(Succeed())
		// A connector job of the same parent does not count for the web.
		Expect(s.Add(ctx, job("c", route, ""), 1)).To(Succeed())
	})

	It("keeps a code to one unfinished job of an owner", func() {
		Expect(s.Add(ctx, job("a", route, "k3"), 4)).To(Succeed())
		elsewhere := job("b", handover.Route{Binding: "b2", Chat: "9"}, "k3")
		Expect(s.Add(ctx, elsewhere, 4)).To(MatchError(handover.ErrCodeTaken))

		theirs := job("c", route, "k3")
		theirs.Owner = "u2"
		Expect(s.Add(ctx, theirs, 4)).To(Succeed())

		setState(s, "a", handover.StateFailed)
		Expect(s.Add(ctx, elsewhere, 4)).To(Succeed())
	})

	It("lets exactly the limit through when many add at once", func() {
		var added atomic.Int32
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				err := s.Add(ctx, job(fmt.Sprintf("j%d", i), route, ""), 4)
				if err == nil {
					added.Add(1)
					return
				}
				Expect(err).To(MatchError(handover.ErrLimit))
			}()
		}
		wg.Wait()
		Expect(added.Load()).To(Equal(int32(4)))
		jobs, err := s.ListRoute(ctx, "u1", route)
		Expect(err).NotTo(HaveOccurred())
		Expect(jobs).To(HaveLen(4))
	})

	It("loses no change when many update at once", func() {
		Expect(s.Add(ctx, job("a", route, ""), 4)).To(Succeed())
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer GinkgoRecover()
				defer wg.Done()
				_, err := s.Update(ctx, "a", func(j *handover.Job) error {
					j.Messages = append(j.Messages, handover.Posted{ID: fmt.Sprint(i)})
					return nil
				})
				Expect(err).NotTo(HaveOccurred())
			}()
		}
		wg.Wait()
		got, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Messages).To(HaveLen(16))
	})

	It("leaves the job as it was when the change fails", func() {
		j := job("a", route, "")
		j.Requests = []handover.Request{{Code: "q1", Status: "open"}}
		Expect(s.Add(ctx, j, 4)).To(Succeed())
		boom := errors.New("boom")
		_, err := s.Update(ctx, "a", func(j *handover.Job) error {
			j.State = handover.StateDone
			j.Requests[0].Status = "answered"
			return boom
		})
		Expect(err).To(MatchError(boom))
		got, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.State).To(Equal(handover.StateRunning))
		Expect(got.Requests[0].Status).To(Equal("open"))
	})

	It("shares no memory with its callers", func() {
		j := job("a", route, "")
		j.Files = []string{"one"}
		Expect(s.Add(ctx, j, 4)).To(Succeed())
		j.Files[0] = "changed"
		got, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Files).To(Equal([]string{"one"}))
		got.Files[0] = "changed"
		again, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Files).To(Equal([]string{"one"}))
	})

	It("does not move a job to another conversation or code", func() {
		Expect(s.Add(ctx, job("a", route, "k3"), 4)).To(Succeed())
		got, err := s.Update(ctx, "a", func(j *handover.Job) error {
			j.ID, j.Owner, j.ParentChat, j.Code = "z", "u2", "p9", "zz"
			j.Route = handover.Route{}
			j.Result = "kept"
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		want := job("a", route, "k3")
		want.Result = "kept"
		Expect(got).To(Equal(want))
		stored, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(stored).To(Equal(want))
	})

	It("finds a job by its worker chat", func() {
		Expect(s.Add(ctx, job("a", route, ""), 4)).To(Succeed())
		Expect(s.Add(ctx, job("b", route, ""), 4)).To(Succeed())
		got, err := s.ByWorker(ctx, "u1", "worker-b")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.ID).To(Equal("b"))
		_, err = s.ByWorker(ctx, "u1", "worker-z")
		Expect(err).To(MatchError(handover.ErrNotFound))
		_, err = s.ByWorker(ctx, "u2", "worker-b")
		Expect(err).To(MatchError(handover.ErrNotFound))
	})

	It("says when a job is unknown", func() {
		_, err := s.Get(ctx, "nope")
		Expect(err).To(MatchError(handover.ErrNotFound))
		_, err = s.Update(ctx, "nope", func(*handover.Job) error { return nil })
		Expect(err).To(MatchError(handover.ErrNotFound))
		Expect(s.Delete(ctx, "nope")).To(Succeed())
	})

	It("does not bring a job that is over back to a state that is not", func() {
		Expect(s.Add(ctx, job("a", route, ""), 9)).To(Succeed())
		setState(s, "a", handover.StateDone)
		_, err := s.Update(ctx, "a", func(j *handover.Job) error {
			j.State = handover.StateWaitingAnswer
			return nil
		})
		Expect(err).To(MatchError(handover.ErrOver))
		got, err := s.Get(ctx, "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.State).To(Equal(handover.StateDone))
		// A change that keeps it over is fine.
		setState(s, "a", handover.StateStopped)
	})

	It("lists the jobs of a route and of a parent chat, oldest first", func() {
		for _, id := range []string{"c", "a", "b"} {
			Expect(s.Add(ctx, job(id, route, ""), 9)).To(Succeed())
		}
		Expect(s.Add(ctx, job("d", handover.Route{Binding: "b1", Chat: "11", Thread: "7"}, ""), 9)).To(Succeed())
		theirs := job("e", route, "")
		theirs.Owner = "u2"
		Expect(s.Add(ctx, theirs, 9)).To(Succeed())
		other := job("f", handover.Route{}, "")
		other.ParentChat = "parent-2"
		Expect(s.Add(ctx, other, 9)).To(Succeed())

		got, err := s.ListRoute(ctx, "u1", route)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(got)).To(Equal([]string{"a", "b", "c"}))
		got, err = s.ListParent(ctx, "u1", "parent")
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(got)).To(Equal([]string{"a", "b", "c", "d"}))
	})

	It("keeps a job working until it is final and every notice is sent", func() {
		Expect(s.Add(ctx, job("a", route, ""), 9)).To(Succeed())
		Expect(s.Add(ctx, job("b", route, ""), 9)).To(Succeed())
		_, err := s.Update(ctx, "a", func(j *handover.Job) error {
			j.State = handover.StateDone
			j.Notices = []handover.Notice{{ID: "n1", Kind: "done"}}
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		setState(s, "b", handover.StateStopped)

		got, err := s.Working(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(got)).To(Equal([]string{"a"}))

		_, err = s.Update(ctx, "a", func(j *handover.Job) error {
			j.Notices[0].Sent = base
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		got, err = s.Working(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeEmpty())
	})

	It("deletes a job and frees its place and code", func() {
		Expect(s.Add(ctx, job("a", route, "k3"), 1)).To(Succeed())
		Expect(s.Delete(ctx, "a")).To(Succeed())
		_, err := s.Get(ctx, "a")
		Expect(err).To(MatchError(handover.ErrNotFound))
		Expect(s.Add(ctx, job("b", route, "k3"), 1)).To(Succeed())
	})

	It("counts expired and stopped jobs as final", func() {
		for _, st := range []handover.State{handover.StateDone, handover.StateFailed, handover.StateStopped, handover.StateExpired} {
			Expect(st.Final()).To(BeTrue(), string(st))
		}
		for _, st := range []handover.State{handover.StateRunning, handover.StateWaitingAnswer, handover.StateWaitingApproval} {
			Expect(st.Final()).To(BeFalse(), string(st))
		}
	})
}

// RunUnreadableSuite checks that a record the store cannot decode is skipped,
// with the others still read, as a restart after a bad write must not stop the
// server from running every other job. open returns a store that holds the job
// given and one more open record that no Job can be read from.
func RunUnreadableSuite(open func(good handover.Job) handover.Store) {
	It("skips a record it cannot read in the lists, and reads the others", func() {
		ctx := context.Background()
		good := job("a", route, "AAAA")
		s := open(good)
		working, err := s.Working(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(working)).To(Equal([]string{"a"}))
		byParent, err := s.ListParent(ctx, "u1", "parent")
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(byParent)).To(Equal([]string{"a"}))
		byRoute, err := s.ListRoute(ctx, "u1", route)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(byRoute)).To(Equal([]string{"a"}))
	})
}

// BrokenJob is the job that RunUnreadableSuite stores unreadable: it has the
// owner, the parent chat and the route of the good job.
func BrokenJob() handover.Job {
	j := job("b", route, "BBBB")
	return j
}
