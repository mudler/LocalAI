package studio

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A worker that calls a write tool of an add-on may get a hold: the write
// waits for a person. The host records it as a request of the job, tells the
// conversation, and gives the worker the outcome as its next message. Only the
// hold that the connection's ask mode causes can be answered in the chat; any
// other waits for the owner in the web UI, and the host says so.

const (
	// noticeApproval and noticeWeb are the notices of a held write: one that
	// the chat can answer, and one that waits for the web UI.
	noticeApproval = "approval"
	noticeWeb      = "web"
	// requestApproval and requestWeb are the kinds of the requests that go
	// with them.
	requestApproval = "approval"
	requestWeb      = "web"

	// holdWriteMode is the hold that the connection's ask mode causes.
	holdWriteMode = "write_mode_propose"

	// handoverHeldText is what the worker is told when its write was held.
	handoverHeldText = "The change waits for the person. End your turn now; the outcome arrives as your next message."

	// handoverMaxFacts is how many facts of a held write are posted. The
	// add-on lists them; the host keeps this many (a cap of its own: the
	// existing text of a held write has none).
	handoverMaxFacts = 8
	// handoverFactKeyRunes is the most of the name of a fact.
	handoverFactKeyRunes = 40
)

// The outcomes that a worker is told, composed by the host from a fixed set.
// Nothing an add-on wrote goes into them.
const (
	holdApplied   = "The change was applied."
	holdCancelled = "The person cancelled the change. It was not applied."
	holdExpired   = "The change expired before anyone confirmed it. It was not applied."
	holdOther     = "The change was not applied."
)

// holdOutcome is the sentence for a state of a stored proposal, or "" while the
// proposal still waits or runs.
func holdOutcome(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "pending", "executing":
		return ""
	case "applied":
		return holdApplied
	case "cancelled", "canceled", "rejected", "dismissed", "denied":
		return holdCancelled
	case "expired":
		return holdExpired
	}
	return holdOther
}

// hostWords are the words that the host's own approval message teaches a
// person, with a code. They are broken wherever the text of a worker or an
// add-on could repeat them.
var hostWords = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(approve|deny)(\s+[A-Za-z0-9]{4}\b)`)

// holdForJob records the held write of the worker of job j as a request of the
// job, and the notice that tells the conversation. It returns the text for the
// worker. It writes the job and nothing else, and refuses on a job that is
// over, so a late tool call adds nothing.
func (h *Handovers) holdForJob(ctx context.Context, j handover.Job, p addontools.HeldProposal) (string, error) {
	cur, err := h.o.Store.Get(ctx, j.ID)
	if err != nil {
		return "", err
	}
	if cur.State.Final() {
		return "", errHandoverOver
	}
	kind, notice := requestWeb, noticeWeb
	if h.asksInChat(ctx, cur, p) {
		kind, notice = requestApproval, noticeApproval
	}
	text := packHold(p)
	err = h.addRequest(ctx, cur.ID, fmt.Sprintf("%d requests wait for the person already: end your turn and wait for them", handoverMaxOpen),
		func(now time.Time) handover.Request {
			exp := now.Add(handoverAskTTL)
			if !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(exp) {
				exp = p.ExpiresAt.UTC()
			}
			return handover.Request{Kind: kind, Text: text, Proposal: p.ID, Digest: p.Digest, Status: handover.RequestOpen, Asked: now, Expires: exp}
		}, notice)
	if err != nil {
		return "", err
	}
	return handoverHeldText, nil
}

// asksInChat says whether the chat of the job can answer the held write: the
// connection's ask mode caused it, the owner enabled confirming in a chat for
// the connection, a paired sender is the owner's own account, and the host can
// act on the proposal. Anything else waits in the web UI.
func (h *Handovers) asksInChat(ctx context.Context, j handover.Job, p addontools.HeldProposal) bool {
	if p.Hold != holdWriteMode || h.svc.addonHolds() == nil {
		return false
	}
	b, why, err := h.bindingOf(ctx, j)
	if err != nil || why != "" {
		return false
	}
	now := h.o.Clock()
	return canAskInChat(b, now) && slices.ContainsFunc(b.Paired, func(x connectors.PairedSender) bool { return b.IsMe(x.SenderID, now) })
}

// packHold keeps what the notice needs of a held write in one string: the
// title, the resource, then one "- key: value" line per fact. Everything is
// from an add-on or a worker, so each part is one flat line, cut, with the
// phrases of the host and the mentions of everyone broken.
func packHold(p addontools.HeldProposal) string {
	one := func(s string, n int) string {
		return inertText(cutRunes(flatten(s), n))
	}
	lines := []string{one(holdTitle(p), maxSummaryRunes), one(p.Resource, maxSummaryRunes)}
	for i, f := range p.Facts {
		if i == handoverMaxFacts {
			break
		}
		lines = append(lines, "- "+one(f.Key, handoverFactKeyRunes)+": "+one(f.Value, contract.MaxFactRunes))
	}
	return strings.Join(lines, "\n")
}

// inertText makes a flat line harmless where it stands next to the sentences
// of the host.
func inertText(s string) string {
	return neutralMentions.ReplaceAllString(plainWorkerText(s), "${1}"+zeroWidth+"${2}")
}

// unpackHold is the title, the " (resource)" part and the fact lines of a
// request that packHold made.
func unpackHold(text string) (title, on string, facts []string) {
	parts := strings.Split(text, "\n")
	title = parts[0]
	if len(parts) > 1 && parts[1] != "" {
		on = " (" + parts[1] + ")"
	}
	if len(parts) > 2 {
		facts = parts[2:]
	}
	return title, on, facts
}

// approvalText is the notice of a held write as the person reads it, and the
// buttons and the hint line that go with it. Only an approval has them.
func (h *Handovers) approvalText(v hostmsg.Voice, j handover.Job, n handover.Notice, agent string) (string, []contract.MessageAction, string) {
	var req handover.Request
	for _, r := range j.Requests {
		if r.Code == n.Request {
			req = r
		}
	}
	title, on, facts := unpackHold(req.Text)
	if n.Kind == noticeWeb {
		return v.T("handover.web", "agent", agent, "job", j.Code, "title", title), nil, ""
	}
	text := v.T("handover.wants", "agent", agent, "job", j.Code, "title", title, "on", on)
	if len(facts) > 0 {
		text += "\n" + strings.Join(facts, "\n")
	}
	id := func(verb string) string { return "handover:" + req.Code + ":" + verb }
	return text, []contract.MessageAction{
		{ID: id("approve"), Label: v.T("handover.approve")},
		{ID: id("deny"), Label: v.T("handover.deny")},
	}, v.T("handover.hint", "code", req.Code)
}

// closeHolds closes the requests of a job that hold a write when the add-on
// says the write is decided (the owner confirmed or cancelled it in the web
// UI, or it lapsed), or when the request ran out of time. The worker gets the
// outcome as an answer. A job that is over keeps its requests as they were. It
// returns the job as stored.
func (h *Handovers) closeHolds(ctx context.Context, j handover.Job) (handover.Job, error) {
	cur, err := h.o.Store.Get(ctx, j.ID)
	if err != nil || cur.State.Final() {
		return cur, err
	}
	holds := h.svc.addonHolds()
	now := h.o.Clock()
	closed := map[string]string{}
	for _, r := range cur.Requests {
		if !r.Pending() || (r.Kind != requestApproval && r.Kind != requestWeb) {
			continue
		}
		out := ""
		if holds != nil && r.Proposal != "" {
			st, err := holds.HeldState(ctx, cur.Owner, r.Proposal)
			if err != nil {
				h.log.Warn("studio: could not read the state of a held write", "job", cur.ID, "error", err)
			} else {
				out = holdOutcome(st.State)
			}
		}
		if out == "" && !r.Expires.IsZero() && !now.Before(r.Expires) {
			out = holdExpired
		}
		if out != "" {
			closed[r.Code] = out
		}
	}
	if len(closed) == 0 {
		return cur, nil
	}
	next, err := h.o.Store.Update(ctx, cur.ID, func(w *handover.Job) error {
		if w.State.Final() {
			return errHandoverMoved
		}
		for i := range w.Requests {
			if out, ok := closed[w.Requests[i].Code]; ok && w.Requests[i].Pending() {
				w.Requests[i].Status, w.Requests[i].Answer = handover.RequestAnswered, out
			}
		}
		w.Updated = h.o.Clock().UTC()
		return nil
	})
	if errors.Is(err, errHandoverMoved) {
		return cur, nil
	}
	if err == nil {
		h.Notify()
	}
	return next, err
}

// workerHold takes a held write of the worker chat of a handover job. taken is
// false for any other chat, which the caller handles as before.
func (s *Service) workerHold(ctx context.Context, rec session.ChatRecord, p addontools.HeldProposal) (text string, taken bool, err error) {
	h := s.handovers
	if h == nil || rec.AgentID == "" || rec.Origin != session.OriginConnector {
		return "", false, nil
	}
	j, err := h.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	switch {
	case errors.Is(err, handover.ErrNotFound):
		return "", false, nil
	case err != nil:
		return "", true, err
	}
	text, err = h.holdForJob(ctx, j, p)
	return text, true, err
}
