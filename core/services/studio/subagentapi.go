package studio

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// SubAgent is a sub-agent run of a conversation and the state of its turn.
type SubAgent struct {
	Chat session.ChatRecord
	Turn store.TurnInfo
	// Loop is the loop or wait that keeps the run going, nil when none does.
	Loop *loops.Loop
	// Handover is the job that the run works on, also after it is over.
	Handover *handover.Job
}

// SubAgentLimit is how many sub-agents one conversation may run in the
// background at once.
func (s *Service) SubAgentLimit() int { return maxBackgroundChildren }

// SubAgents lists the sub-agent runs of a conversation, oldest first, with
// their state. It reads the store, so it shows runs started on any frontend.
func (s *Service) SubAgents(ctx context.Context, user, parent string) ([]SubAgent, error) {
	p := principal(user)
	if _, err := s.getChatEffective(ctx, p, parent); err != nil {
		return nil, err
	}
	kids, err := s.d.Store.ListChildren(ctx, p, parent)
	if err != nil {
		return nil, err
	}
	// The worker of an open web job is at work until the job is over, also
	// between turns while it waits for a person: the list offers its stop.
	jobs, err := s.jobsOf(ctx, p, parent)
	if err != nil {
		s.log.Warn("studio: could not read the handover jobs of a chat", "chat", parent, "error", err)
	}
	out := make([]SubAgent, 0, len(kids))
	for _, k := range kids {
		info, err := s.d.Store.Turn(ctx, p, k.ID)
		if err != nil {
			continue // deleted meanwhile
		}
		// A sub-agent that waits for its loop is not finished.
		holder := s.holdingLoop(ctx, p, k.ID)
		var job *handover.Job
		if j, ok := jobs[k.ID]; ok {
			job = &j
		}
		if job != nil && webJob(*job) && !job.State.Final() || holder != nil {
			info.Running = true
		}
		out = append(out, SubAgent{Chat: k, Turn: info, Loop: holder, Handover: job})
	}
	return out, nil
}

// subAgent returns the child if it is a sub-agent run of parent, else ErrNotFound.
func (s *Service) subAgent(ctx context.Context, p, parent, child string) (session.ChatRecord, error) {
	rec, err := s.getChatEffective(ctx, p, child)
	if err != nil {
		return session.ChatRecord{}, err
	}
	if rec.Kind != session.KindSubAgent || rec.ParentID != parent {
		return session.ChatRecord{}, session.ErrNotFound
	}
	return rec, nil
}

// SubAgentMessages reads the transcript of a sub-agent run of a conversation.
func (s *Service) SubAgentMessages(ctx context.Context, user, parent, child string, after int64, limit int) ([]session.Entry, error) {
	p := principal(user)
	if _, err := s.subAgent(ctx, p, parent, child); err != nil {
		return nil, err
	}
	return s.visibleEntries(ctx, child, after, limit)
}

// StopSubAgent ends the running turn of a sub-agent run. The parent goes on;
// the stopped run reaches it as a failed sub-agent. The worker of a handover
// job stops the job, also when no turn of it runs.
func (s *Service) StopSubAgent(ctx context.Context, user, parent, child string) error {
	p := principal(user)
	if _, err := s.subAgent(ctx, p, parent, child); err != nil {
		return err
	}
	if h := s.handovers; h != nil {
		// A job that cannot be read must not pass for none: stopping only the
		// turn would leave it running.
		switch j, err := h.o.Store.ByWorker(ctx, p, child); {
		case errors.Is(err, handover.ErrNotFound):
		case err != nil:
			return fmt.Errorf("studio: read the handover job of a sub-agent: %w", err)
		case !j.State.Final():
			return h.StopWorker(ctx, p, child, handoverStoppedByUser)
		}
	}
	return s.Stop(ctx, p, child)
}

// Errors of a decision of a held write from the web UI. Their messages are
// sentences for the person.
var (
	// ErrApprovalRetry means nothing was changed: the request is still open.
	ErrApprovalRetry = errors.New("studio: the change could not be checked now; try again")
	// ErrApprovalFailed means the change was not applied, or its outcome is
	// not known.
	ErrApprovalFailed = errors.New("studio: the change was not applied")
	// ErrNotAtPage means the decision did not come from the person's own
	// browser session.
	ErrNotAtPage = errors.New("studio: only the person can decide this")
)

// handoverDecisionError carries the sentence of a decision that did not go
// as asked, under the error that names its kind.
type handoverDecisionError struct {
	kind     error
	sentence string
}

func (e *handoverDecisionError) Error() string { return e.sentence }
func (e *handoverDecisionError) Unwrap() error { return e.kind }

// jobOfSubAgent returns the job of the sub-agent child of the chat parent of
// the user, else session.ErrNotFound.
func (s *Service) jobOfSubAgent(ctx context.Context, p, parent, child string) (handover.Job, error) {
	rec, err := s.subAgent(ctx, p, parent, child)
	if err != nil {
		return handover.Job{}, err
	}
	j, ok, err := s.jobOfWorker(ctx, rec)
	switch {
	case err != nil:
		return handover.Job{}, fmt.Errorf("studio: read the handover job of a sub-agent: %w", err)
	case !ok || j.ParentChat != parent || j.Owner != p:
		return handover.Job{}, session.ErrNotFound
	}
	return j, nil
}

// AnswerSubAgent answers the question under the code request of the job of a
// sub-agent. A request that is not open is ErrRequestClosed.
func (s *Service) AnswerSubAgent(ctx context.Context, user, parent, child, request, text string) error {
	p := principal(user)
	j, err := s.jobOfSubAgent(ctx, p, parent, child)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: the answer is empty", session.ErrInvalid)
	}
	return s.handovers.answer(ctx, j.ID, request, text, p)
}

// ApproveSubAgent approves or denies the held write under the code request of
// the job of a sub-agent. ctx must carry the person who decides
// (WithPersonConfirm): the person is the owner, so no pairing is asked for.
func (s *Service) ApproveSubAgent(ctx context.Context, user, parent, child, request string, approve bool) error {
	p := principal(user)
	j, err := s.jobOfSubAgent(ctx, p, parent, child)
	if err != nil {
		return err
	}
	if _, ok := PersonConfirm(ctx); !ok {
		return ErrNotAtPage
	}
	if _, ok := heldRequest(j, request); !ok {
		return ErrRequestClosed
	}
	// The change must not be cut in the middle because the page went away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), handoverDecideTTL)
	defer cancel()
	d, err := s.handovers.decide(ctx, j.ID, request, approve, p)
	if err != nil {
		return err
	}
	if d.end != nil {
		return &handoverDecisionError{kind: d.end, sentence: d.reply}
	}
	return nil
}

// RequestText is what a request of a job asks, for a person to read. It is the
// text of a worker or an add-on, to be shown as text only. It never names the
// held proposal or its digest.
func RequestText(r handover.Request) string {
	if !holdsWrite(r) {
		return r.Text
	}
	title, on, facts := unpackHold(r.Text)
	if n := len(facts); n > 0 && facts[n-1] == holdMore {
		facts[n-1] = "…"
	}
	return strings.Join(append([]string{title + on}, facts...), "\n")
}
