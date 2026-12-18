package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// deliverWeb gives the web chat of a job what the job owes it: the result as a
// message of the chat, a question or a held write as an Inbox item that links
// to the chat. Nothing of a web job goes to a platform.
//
// A notice is claimed before it is sent, as a connector notice is, so two
// passes do not both send it. A process that stops between the send and the
// mark leaves the claim, which lapses after handoverClaimTTL; the pass that
// takes it again looks for the message in the chat first. The result therefore
// reaches the chat once, and twice only if the person removed it from the
// transcript or from the waiting messages in that time.
func (h *Handovers) deliverWeb(ctx context.Context, j handover.Job) error {
	for {
		cur, err := h.o.Store.Get(ctx, j.ID)
		if errors.Is(err, handover.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		n, ok := nextNotice(cur)
		if !ok || (!n.Claimed.IsZero() && h.o.Clock().Sub(n.Claimed) < handoverClaimTTL) {
			return nil
		}
		// A chat that was deleted has nothing to hear: the notice is closed, or
		// the job would be tried at every pass.
		_, err = h.svc.getChatEffective(ctx, cur.Owner, cur.ParentChat)
		gone := errors.Is(err, session.ErrNotFound)
		if err != nil && !gone {
			return err
		}
		last := int64(0)
		if !gone && n.Kind == string(handover.StateDone) && n.After == 0 {
			if last, _, err = h.svc.lastSeq(ctx, cur.ParentChat, 0); err != nil {
				return err
			}
		}
		again := !n.Claimed.IsZero() || n.After != 0
		claim := h.o.Clock().UTC()
		cur, ok, err = h.claim(ctx, cur.ID, n, claim, last)
		if err != nil || !ok {
			return err
		}
		n = cur.Notices[noticeIndex(&cur, n.ID)]
		switch {
		case gone:
		case n.Kind == string(handover.StateDone):
			// The sends of a result fail on their own count, apart from the
			// starts of the worker.
			failing := "result:" + cur.ID
			if err := h.deliverResult(ctx, cur, n, again); err != nil {
				if ctx.Err() != nil {
					h.release(ctx, cur.ID, n.ID, claim)
					return nil
				}
				since, first := h.startFailed(failing)
				if first || h.o.Clock().Sub(since) < handoverStartWindow {
					h.release(ctx, cur.ID, n.ID, claim)
					if first {
						return err
					}
					return nil
				}
				h.log.Warn("studio: the result of a sub-agent could not be sent to its chat", "job", cur.ID, "error", err)
				h.fallback(ctx, cur, n, h.sentence(ctx, cur, n))
				h.started(failing)
				continue
			}
			h.started(failing)
		case handoverAsks(n.Kind):
			if (n.Kind == noticeApproval || n.Kind == noticeWeb) && h.holdDecided(ctx, cur, n) {
				break
			}
			// fallback marks the notice; one it cannot add stays claimed.
			h.fallback(ctx, cur, n, h.webSentence(cur, n))
			continue
		}
		if !h.mark(ctx, cur, n, "") {
			return nil
		}
	}
}

// deliverResult sends the result of a web job to its chat, as the end of a background
// sub-agent does. again says that a pass claimed the notice before.
func (h *Handovers) deliverResult(ctx context.Context, j handover.Job, n handover.Notice, again bool) error {
	// A wait armed since the job ended wakes the chat with the result.
	if h.svc.agentWaitArmed(ctx, j.Owner, j.ParentChat, j.WorkerChat) {
		return nil
	}
	msg := subAgentFinished(subAgentTitle(j.AgentName, j.Task), j.Result)
	if again {
		there, err := h.svc.wasGiven(ctx, j.Owner, j.ParentChat, n.After, msg)
		if err != nil || there {
			return err
		}
	}
	// send, as at the end of a background sub-agent: the message waits behind a
	// running turn. SendWithFiles would add the result of a confirmed tool as a
	// directive, and a message with one cannot wait.
	err := h.svc.reportToParent(context.WithoutCancel(ctx), j.Owner, j.ParentChat, session.Message{Text: msg})
	if errors.Is(err, session.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("studio: tell a chat that a sub-agent finished: %w", err)
	}
	return nil
}

// wasGiven reports whether the chat holds msg, in its transcript after seq or
// among its waiting messages.
func (s *Service) wasGiven(ctx context.Context, p, conv string, seq int64, msg string) (bool, error) {
	// A waiting message may be joined with others, and trimmed.
	msg = strings.TrimSpace(msg)
	waiting, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil {
		return false, err
	}
	for _, w := range waiting {
		if strings.Contains(w.Text, msg) {
			return true, nil
		}
	}
	for {
		entries, err := s.d.Store.Entries(ctx, conv, seq, handoverPage)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(entries, func(e session.Entry) bool { return e.Role == session.RoleUser && strings.Contains(e.Text, msg) }) {
			return true, nil
		}
		if len(entries) < handoverPage {
			return false, nil
		}
		seq = entries[len(entries)-1].Seq
	}
}

// webSentence is the text of the Inbox item of a question or a held write of a
// web job. A held write is named with the page that decides it.
func (h *Handovers) webSentence(j handover.Job, n handover.Notice) string {
	if n.Kind == noticeApproval {
		n.Kind = noticeWeb
	}
	var v hostmsg.Voice
	agent := cutRunes(flatten(j.AgentName), handoverAgentRunes)
	if n.Kind == noticeWeb {
		text, _, _ := h.approvalText(v, j, n, agent)
		return reportText(text)
	}
	var q string
	for _, r := range j.Requests {
		if r.Code == n.Request {
			q = r.Text
		}
	}
	return reportText(v.T("handover.asks", "agent", agent, "code", n.Request, "question", plainWorkerText(cutRunes(strings.TrimSpace(q), handoverAskRunes))))
}
