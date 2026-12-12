package studio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A worker that calls a write tool of an add-on may get a hold: the write
// waits for a person. The host records it as a request of the job, tells the
// conversation, and gives the worker the outcome as its next message. Only the
// hold that the connection's ask mode causes can be approved or denied in the chat; any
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
	// handoverActionPrefix starts the data of the buttons of an approval.
	handoverActionPrefix = "handover:"
	// handoverFactKeyRunes is the most of the name of a fact.
	handoverFactKeyRunes = 40
	// handoverDecideTTL is how long a claimed decision may stay unfinished
	// before the state of the add-on settles it.
	handoverDecideTTL = 2 * time.Minute
)

// The outcomes that a worker is told, composed by the host from a fixed set.
// Nothing an add-on wrote goes into them.
const (
	holdApplied   = "The change was applied."
	holdCancelled = "The person cancelled the change. It was not applied."
	holdExpired   = "The change expired before anyone confirmed it. It was not applied."
	holdUnknown   = "The outcome is not known. Do not repeat the change."
	// holdNotMade ends the refusal of a hold that was withdrawn.
	holdNotMade = "The change was not made."

	// holdMore is the last line of a packed hold that left something out. A
	// fact line starts with "- ", so no add-on can write it.
	holdMore = "+"
)

// holdOutcome is the sentence for a state of a stored proposal, or "" while the
// proposal still waits or runs. A state that does not say whether the change
// ran, or one the host does not know, is never reported as not applied.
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
	return holdUnknown
}

// hostWords are the words that the host's own approval message teaches a
// person, with a code. They are broken wherever the text of a worker or an
// add-on could repeat them.
var hostWords = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(approve|deny)(\s+[A-Za-z0-9]{4}\b)`)

// holdForJob records the held write of the worker of job j as a request of the
// job, and the notice that tells the conversation. It returns the text for the
// worker. It refuses on a job that is over, so a late tool call adds nothing.
// A hold that is refused is withdrawn: nobody would be told of it.
func (h *Handovers) holdForJob(ctx context.Context, j handover.Job, p addontools.HeldProposal) (string, error) {
	if err := h.recordHold(ctx, j.ID, p); err != nil {
		if errors.Is(err, errHandoverOver) {
			err = errors.New("the job is over")
		}
		return "", h.refuseHold(ctx, j.Owner, p, err)
	}
	return handoverHeldText, nil
}

// refuseHold withdraws a held write that the job cannot keep and returns the
// error that the worker reads, which says whether the change was made.
func (h *Handovers) refuseHold(ctx context.Context, owner string, p addontools.HeldProposal, cause error) error {
	end := holdUnknown
	if h.withdraw(context.WithoutCancel(ctx), owner, p.ID) {
		end = holdNotMade
	}
	return fmt.Errorf("%w. %s", cause, end)
}

// withdraw cancels a stored proposal and reports whether it did. Only a
// proposal that still waits can be cancelled.
func (h *Handovers) withdraw(ctx context.Context, owner, id string) bool {
	holds := h.svc.addonHolds()
	if holds == nil || id == "" {
		return false
	}
	if err := holds.CancelHeld(ctx, owner, id); err != nil {
		h.log.Warn("studio: could not withdraw a held write", "error", err)
		return false
	}
	return true
}

// withdrawHolds cancels the held writes of a job that is over and still wait:
// nobody is left to hear how they end.
func (h *Handovers) withdrawHolds(ctx context.Context, j handover.Job) {
	for _, r := range j.Requests {
		if r.Pending() && holdsWrite(r) {
			h.withdraw(context.WithoutCancel(ctx), j.Owner, r.Proposal)
		}
	}
}

// pendingHold says whether a request is about a held write that still waits.
func pendingHold(r handover.Request) bool { return r.Pending() && holdsWrite(r) }

// holdNonce ties the buttons of an approval to one change: the code of a closed
// request is given out again, and an old button must not decide the newer one.
// The hold ID itself never leaves the host.
func holdNonce(r handover.Request) string {
	sum := sha256.Sum256([]byte(r.Proposal + "\x00" + r.Asked.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:4])
}

// holdsWrite says whether a request is about a held write.
func holdsWrite(r handover.Request) bool {
	return r.Kind == requestApproval || r.Kind == requestWeb
}

// holdDecided says whether the held write of a notice was decided before the
// notice went out, so that there is nothing left to ask.
func (h *Handovers) holdDecided(ctx context.Context, j handover.Job, n handover.Notice) bool {
	i := slices.IndexFunc(j.Requests, func(r handover.Request) bool { return r.Code == n.Request })
	if i < 0 || !j.Requests[i].Pending() {
		return true
	}
	holds := h.svc.addonHolds()
	if holds == nil {
		return false
	}
	st, err := holds.HeldState(ctx, j.Owner, j.Requests[i].Proposal)
	if err != nil {
		return false
	}
	return st.State != "" && st.State != "pending"
}

func (h *Handovers) recordHold(ctx context.Context, id string, p addontools.HeldProposal) error {
	cur, err := h.o.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if cur.State.Final() {
		return errHandoverOver
	}
	kind, notice := requestWeb, noticeWeb
	// The owner answers any held write of a web job in the web UI.
	if webJob(cur) || h.asksInChat(ctx, cur, p) {
		kind, notice = requestApproval, noticeApproval
	}
	text := packHold(p)
	connection := inertText(cutRunes(flatten(p.Connection), maxSummaryRunes))
	return h.addRequest(ctx, cur.ID, fmt.Sprintf("%d requests wait for the person already: end your turn and wait for them", handoverMaxOpen),
		func(now time.Time) handover.Request {
			exp := now.Add(handoverAskTTL)
			if !p.ExpiresAt.IsZero() && p.ExpiresAt.Before(exp) {
				exp = p.ExpiresAt.UTC()
			}
			return handover.Request{Kind: kind, Text: text, Connection: connection, Proposal: p.ID, Digest: p.Digest, Status: handover.RequestOpen, Asked: now, Expires: exp}
		}, notice)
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
// title, the resource, then one "- key: value" line per fact, and holdMore when
// anything was cut or left out. Everything is from an add-on or a worker, so
// each part is one flat line, cut, with the phrases of the host and the
// mentions of everyone broken.
func packHold(p addontools.HeldProposal) string {
	more := len(p.Facts) > handoverMaxFacts
	one := func(s string, n int) string {
		s = flatten(s)
		more = more || utf8.RuneCountInString(s) > n
		return inertText(cutRunes(s, n))
	}
	lines := []string{one(holdTitle(p), maxSummaryRunes), one(p.Resource, maxSummaryRunes)}
	for i, f := range p.Facts {
		if i == handoverMaxFacts {
			break
		}
		// The host that reads the tool definition cuts a long value itself.
		more = more || strings.HasSuffix(f.Value, "…")
		lines = append(lines, "- "+one(f.Key, handoverFactKeyRunes)+": "+one(f.Value, contract.MaxFactRunes))
	}
	if more {
		lines = append(lines, holdMore)
	}
	return strings.Join(lines, "\n")
}

// inertText makes a flat line harmless where it stands next to the sentences
// of the host.
func inertText(s string) string {
	return neutralMentions.ReplaceAllString(plainWorkerText(s), "${1}"+zeroWidth+"${2}")
}

// unpackHold is the title, the " (resource)" part and the fact lines of a
// request that packHold made; the last line may be holdMore.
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
		if facts[len(facts)-1] == holdMore {
			facts = append(facts[:len(facts)-1], v.T("handover.full"))
		}
		text += "\n" + strings.Join(facts, "\n")
	}
	id := func(verb string) string { return handoverActionPrefix + req.Code + ":" + verb + ":" + holdNonce(req) }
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
	// The requests to change, as they were read, and the outcome of each; ""
	// reopens one whose claim lapsed.
	seen, outcomes := map[string]handover.Request{}, map[string]string{}
	for _, r := range cur.Requests {
		if !r.Pending() || !holdsWrite(r) {
			continue
		}
		// A claimed request is being decided: it is left to whoever claimed
		// it, unless that one never finished.
		lapsed := r.Status == handover.RequestAnswering
		if lapsed && now.Sub(r.Claimed) < handoverDecideTTL {
			continue
		}
		out, state, read := "", "", false
		if holds != nil && r.Proposal != "" {
			st, err := holds.HeldState(ctx, cur.Owner, r.Proposal)
			if err != nil {
				if h.warnDue(cur.ID) {
					h.log.Warn("studio: could not read the state of a held write", "job", cur.ID, "error", err)
				}
			} else {
				state, read, out = st.State, true, holdOutcome(st.State)
			}
		}
		// A change that may have been sent by the one who claimed it is never
		// sent again: only one that still waits is reopened.
		if lapsed && read && out == "" && state != "pending" {
			out = holdUnknown
		}
		if out == "" && !r.Expires.IsZero() && !now.Before(r.Expires) {
			switch {
			case !read:
				out = holdUnknown
			case state == "executing":
				// It runs now: its state says how it ended. One that never
				// gets there would hold the job for ever.
				if !now.Before(r.Expires.Add(handoverDecideTTL)) {
					out = holdUnknown
				}
			case h.withdraw(ctx, cur.Owner, r.Proposal):
				// Only a withdrawn hold can no longer be applied.
				out = holdExpired
			default:
				out = holdUnknown
			}
		}
		if out != "" || lapsed && read && state == "pending" {
			seen[r.Code], outcomes[r.Code] = r, out
		}
	}
	if len(seen) == 0 {
		return cur, nil
	}
	next, err := h.o.Store.Update(ctx, cur.ID, func(w *handover.Job) error {
		if w.State.Final() {
			return errHandoverMoved
		}
		for i := range w.Requests {
			q := &w.Requests[i]
			// One that was claimed or decided since it was read is left alone.
			was, ok := seen[q.Code]
			if !ok || q.Status != was.Status || !q.Claimed.Equal(was.Claimed) {
				continue
			}
			if out := outcomes[q.Code]; out != "" {
				q.Status, q.Answer = handover.RequestAnswered, out
			} else {
				q.Status, q.Claimed = handover.RequestOpen, time.Time{}
			}
		}
		w.Updated = h.o.Clock().UTC()
		return nil
	})
	if errors.Is(err, errHandoverMoved) {
		return cur, nil
	}
	if err == nil {
		h.changed(next)
		h.Notify()
	}
	return next, err
}

// heldRequest is the request of a job that holds a write under code.
func heldRequest(j handover.Job, code string) (handover.Request, bool) {
	for _, r := range j.Requests {
		if holdsWrite(r) && strings.EqualFold(r.Code, code) {
			return r, true
		}
	}
	return handover.Request{}, false
}

// heldHere are the jobs that a message in the place of m may be about: those
// that work, and those of the route that are over and told everything, which
// still have their messages.
func (h *Handovers) heldHere(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage) []handover.Job {
	jobs := h.jobsHere(ctx, b, m)
	for _, thread := range []string{m.Thread, ""} {
		old, err := h.o.Store.ListRoute(ctx, principal(b.Owner), handover.Route{Binding: b.ID, Chat: m.Chat, Thread: thread})
		if err != nil {
			h.log.Warn("studio: could not list the handover jobs for a reply", "error", err)
			continue
		}
		for _, j := range old {
			if !slices.ContainsFunc(jobs, func(x handover.Job) bool { return x.ID == j.ID }) {
				jobs = append(jobs, j)
			}
		}
	}
	return jobs
}

// answerApproval takes what answers a held write of a worker: a tap on its
// buttons, a reply to the message that told of it, or "approve CODE" with the
// code of one of this place. Only an approval is decided here, and only by the
// owner's own account that may confirm; anything else is pointed to the web UI.
// It must come before the other answers of the host: a "yes" sent to such a
// message would confirm another write that waits in the chat.
func (c *Connectors) answerApproval(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, say func(string), v hostmsg.Voice) bool {
	tap := strings.HasPrefix(m.Action, handoverActionPrefix)
	useWeb := func() bool {
		say(v.T("handover.use_web"))
		return true
	}
	h := c.svc.handovers
	if h == nil || m.Chat == "" || m.Action != "" && !tap {
		return tap && useWeb()
	}
	var (
		approve, decides bool
		code, nonce      string
	)
	if tap {
		var rest, verb string
		code, rest, _ = strings.Cut(strings.TrimPrefix(m.Action, handoverActionPrefix), ":")
		verb, nonce, _ = strings.Cut(rest, ":")
		approve, decides = verb == "approve", verb == "approve" || verb == "deny"
		if !decides {
			return useWeb()
		}
	} else {
		approve, code, decides = parseApproval(stripQuote(m.Text))
		if !decides && m.ReplyTo == "" && m.Thread == "" {
			return false
		}
	}
	// A button names one change; typed words name the code only.
	same := func(r handover.Request) bool { return !tap || nonce == holdNonce(r) }
	outdated := func(code string) bool {
		say(v.T("handover.decided", "code", strings.ToUpper(code)))
		return true
	}
	jobs := h.heldHere(ctx, b, m)
	var (
		job   handover.Job
		req   handover.Request
		found bool
	)
	// The message that was answered names the request, whatever its code:
	// codes come back once a request is closed.
	if j, posted, ok := repliedJob(jobs, m); ok {
		i := slices.IndexFunc(j.Requests, func(r handover.Request) bool { return r.Code == posted.Request })
		switch {
		case posted.Request == "" || i < 0:
		case !holdsWrite(j.Requests[i]):
			// A reply to a question is its answer, whatever it says.
			if !tap {
				return false
			}
			return useWeb()
		default:
			job, req, found = j, j.Requests[i], true
			if code != "" && !strings.EqualFold(code, req.Code) {
				if tap {
					return useWeb()
				}
				// Two codes point at two things: nothing is decided.
				decides = false
			}
		}
	}
	if !found {
		if code == "" {
			return tap && useWeb()
		}
		var waits, closed []handover.Job
		older := false
		for _, j := range jobs {
			switch r, ok := heldRequest(j, code); {
			case !ok:
			case !same(r):
				older = true
			case r.Pending() && !j.State.Final():
				waits = append(waits, j)
			default:
				closed = append(closed, j)
			}
		}
		switch {
		case len(waits) > 1:
			return useWeb()
		case len(waits) == 1:
			job = waits[0]
		// A closed code may belong to another thing of the chat by now.
		case len(closed) > 0 && (tap || !c.svc.takenCodes(ctx, b.Owner, b.ID)[strings.ToUpper(code)]):
			job = slices.MaxFunc(closed, func(a, z handover.Job) int { return a.Created.Compare(z.Created) })
		case older:
			return outdated(code)
		default:
			return tap && useWeb()
		}
		req, _ = heldRequest(job, code)
	}
	if req.Kind != requestApproval {
		return useWeb()
	}
	if !c.mayDecide(ctx, b, m, job) {
		c.holdAudit(ctx, proposals.ActionRefuse, holdRecordOf(job, req), "not allowed; "+byTextFrom(m.SenderID))
		return useWeb()
	}
	if !same(req) {
		return outdated(req.Code)
	}
	if !decides {
		if req.Pending() && !job.State.Final() {
			say(v.T("handover.hint", "code", req.Code))
		} else {
			say(v.T(closedKey(req), "code", req.Code))
		}
		return true
	}
	reply, err := h.decideApproval(ctx, job.ID, req.Code, approve, m.SenderID)
	if err != nil {
		c.log.Warn("studio: could not decide a held write of a handover job", "job", job.ID, "error", err)
		reply = v.T("unavailable")
	}
	say(reply)
	return true
}

// mayDecide says whether the sender of m may approve or deny a write of job j
// now: the owner's own account that may confirm writes in a chat. The binding
// is read again, since the mark, the pairing and the permission can change
// while a change waits.
func (c *Connectors) mayDecide(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, j handover.Job) bool {
	cur, err := c.o.Store.GetBinding(ctx, b.ID)
	if err != nil || !cur.Enabled || cur.CredentialsOnly() || principal(cur.Owner) != j.Owner || m.Chat != j.Route.Chat {
		return false
	}
	// The thread of the job, or one under a message of the job.
	if m.Thread != j.Route.Thread && !slices.ContainsFunc(j.Messages, func(p handover.Posted) bool { return p.ID == m.Thread }) {
		return false
	}
	return cur.IsMe(m.SenderID, c.o.Clock()) && c.mayAnswerHold(ctx, cur, m)
}

// holdRecordOf is a held write of a job as the audit and the latest decisions
// of a connection take it.
func holdRecordOf(j handover.Job, r handover.Request) contract.ChangeProposal {
	title, on, _ := unpackHold(r.Text)
	return contract.ChangeProposal{ID: j.ID + "/" + r.Code, Owner: j.Owner, Agent: j.AgentID, Kind: addonHoldKind, Scope: contract.ScopeChannel,
		Target: r.Proposal, Content: r.Digest, Summary: cleanSummary(title + on),
		Source: contract.ChangeSource{Kind: "connector", ID: j.Route.Binding, Chat: j.WorkerChat, Thread: j.Route.Thread, Sender: j.Sender.ID}}
}

// closedKey is the sentence for a request that no longer waits.
func closedKey(r handover.Request) string {
	switch r.Answer {
	case holdExpired:
		return "handover.lapsed"
	case holdUnknown:
		return "handover.unknown"
	}
	return "handover.decided"
}

// decision is how one claimed request ends.
type decision struct {
	// answer is what the worker is told; "" reopens the request.
	answer string
	// reply is what the person is told.
	reply string
	// end is nil when the change was applied or cancelled as asked, else
	// ErrRequestClosed, ErrApprovalRetry or ErrApprovalFailed.
	end error
}

type personConfirmKey struct{}

// WithPersonConfirm marks ctx as the decision of a held write by a person at a
// page of the web UI, who confirms as a. The HTTP layer sets it only after it
// checked that the request is the person's own browser session; no tool or
// model can set it. The add-on host then confirms as that session, as its
// proposals page does, and not as a chat.
func WithPersonConfirm(ctx context.Context, a contract.Actor) context.Context {
	return context.WithValue(ctx, personConfirmKey{}, a)
}

// PersonConfirm returns the person that WithPersonConfirm put in ctx.
func PersonConfirm(ctx context.Context) (contract.Actor, bool) {
	a, ok := ctx.Value(personConfirmKey{}).(contract.Actor)
	return a, ok
}

// decideApproval approves or denies the held write under requestCode of a job
// and returns what to tell the person, whose right to decide the caller has
// checked.
func (h *Handovers) decideApproval(ctx context.Context, jobID, requestCode string, approve bool, by string) (string, error) {
	d, err := h.decide(ctx, jobID, requestCode, approve, by)
	return d.reply, err
}

// decide is decideApproval with the way the decision ended. The request is
// claimed in the store first, so two answers, here or on two frontends, run
// the change once. A person at the page (WithPersonConfirm) may also decide a
// write that no chat can.
func (h *Handovers) decide(ctx context.Context, jobID, requestCode string, approve bool, by string) (decision, error) {
	j, err := h.o.Store.Get(ctx, jobID)
	if err != nil {
		return decision{}, err
	}
	_, page := PersonConfirm(ctx)
	v := hostmsg.Voice{Lang: hostmsg.English}
	if !page {
		c := h.svc.connectors
		if c == nil {
			return decision{}, errors.New("studio: no connectors")
		}
		v = c.voiceOf(ctx, j.Route.Binding, by, j.Route.Chat)
	}
	r, ok := heldRequest(j, requestCode)
	if !ok || r.Kind != requestApproval && !page {
		return decision{reply: v.T("handover.use_web"), end: ErrRequestClosed}, nil
	}
	say := func(key string) string { return v.T(key, "code", r.Code) }
	due := func(r handover.Request) bool {
		now := h.o.Clock()
		return r.Status == handover.RequestOpen && !r.Expires.IsZero() && !now.Before(r.Expires) ||
			r.Status == handover.RequestAnswering && now.Sub(r.Claimed) >= handoverDecideTTL
	}
	// An expired request, and a claim that nobody finished, are first brought
	// up to date with what the add-on says.
	if !j.State.Final() && due(r) {
		if j, err = h.closeHolds(ctx, j); err != nil {
			return decision{}, err
		}
		r, _ = heldRequest(j, requestCode)
	}
	claim := h.o.Clock().UTC()
	var cur handover.Request
	_, err = h.o.Store.Update(ctx, j.ID, func(w *handover.Job) error {
		for i := range w.Requests {
			q := &w.Requests[i]
			if q.Code != r.Code {
				continue
			}
			cur = *q
			if w.State.Final() || !waiting(*q, claim) || q.Proposal != r.Proposal {
				return errHandoverMoved
			}
			q.Status, q.Claimed, q.By = handover.RequestAnswering, claim, by
			w.Updated = claim
			return nil
		}
		return errHandoverMoved
	})
	switch {
	case errors.Is(err, errHandoverMoved):
		switch {
		case cur.Status == handover.RequestAnswering:
			return decision{reply: say("handover.deciding"), end: ErrRequestClosed}, nil
		// Still open: it is expired and runs in the add-on.
		case cur.Status == handover.RequestOpen && !j.State.Final():
			return decision{reply: say("handover.deciding"), end: ErrRequestClosed}, nil
		}
		return decision{reply: say(closedKey(cur)), end: ErrRequestClosed}, nil
	case err != nil:
		return decision{}, err
	}
	d := h.runDecision(ctx, j, cur, approve, by, v)
	// The change may have run: its outcome is kept even when the message that
	// decided it is cut off. A claim that cannot be written lapses, and the
	// state of the add-on then closes it.
	_, err = h.o.Store.Update(context.WithoutCancel(ctx), j.ID, func(w *handover.Job) error {
		for i := range w.Requests {
			q := &w.Requests[i]
			if q.Code != r.Code || q.Status != handover.RequestAnswering || !q.Claimed.Equal(claim) {
				continue
			}
			if d.answer == "" {
				q.Status, q.Claimed, q.By = handover.RequestOpen, time.Time{}, ""
			} else {
				q.Status, q.Answer = handover.RequestAnswered, d.answer
			}
			w.Updated = h.o.Clock().UTC()
			return nil
		}
		return errHandoverMoved
	})
	if err != nil && !errors.Is(err, errHandoverMoved) {
		h.log.Warn("studio: could not record the decision of a held write", "job", j.ID, "error", err)
	}
	h.changed(j)
	h.Notify()
	return d, nil
}

// runDecision confirms or cancels the claimed request r with the add-on. It
// says "not applied" only when that is known.
func (h *Handovers) runDecision(ctx context.Context, j handover.Job, r handover.Request, approve bool, by string, v hostmsg.Voice) decision {
	c := h.svc.connectors
	p := holdRecordOf(j, r)
	_, page := PersonConfirm(ctx)
	detail := byTextFrom(by)
	if page {
		detail = "in the web UI by " + by
	}
	detail += "; " + byAsker(j.Sender.ID)
	audit := func(action string, what string) {
		if ch := h.svc.changes; ch != nil {
			ch.audit(ctx, action, p, 0, what)
		}
	}
	// The latest decisions of a connection; a web job has none.
	record := func(outcome, reason string, status int) {
		switch {
		case c == nil || j.Route.Binding == "":
		case page:
			// As a hold that the owner answered on the add-on page.
			c.recordHoldEvent(p, outcome, "", status, "")
		default:
			c.recordHoldEvent(p, outcome, reason, status, by)
		}
	}
	say := func(key string, args ...any) string { return v.T(key, append([]any{"code", r.Code}, args...)...) }
	agent := cutRunes(flatten(j.AgentName), handoverAgentRunes)
	holds := h.svc.addonHolds()
	retry := decision{reply: say("handover.retry"), end: ErrApprovalRetry}
	if holds == nil {
		return retry
	}
	state, err := holds.HeldState(ctx, j.Owner, r.Proposal)
	switch {
	case err != nil:
		h.log.Warn("studio: could not read the state of a held write", "job", j.ID, "error", err)
		return retry
	case state.State != "pending":
		// The owner decided it in the web UI, or it lapsed there.
		out := holdOutcome(state.State)
		if out == "" {
			return decision{reply: say("handover.deciding"), end: ErrRequestClosed}
		}
		return decision{answer: out, reply: say(closedKey(handover.Request{Answer: out})), end: ErrRequestClosed}
	// Cancelling is safe whatever the change has become.
	case approve && state.Digest != r.Digest:
		audit(proposals.ActionRefuse, "digest differs; "+detail)
		return decision{reply: say("handover.changed"), end: ErrRequestClosed}
	}
	if !approve {
		if err := holds.CancelHeld(ctx, j.Owner, r.Proposal); err != nil {
			h.log.Warn("studio: could not cancel a held write", "job", j.ID, "error", err)
			audit(proposals.ActionRefuse, "cancel failed; "+detail)
			return retry
		}
		audit(proposals.ActionDismiss, detail)
		record(OutcomeCancelled, reasonChatCancelled, 0)
		return decision{answer: holdCancelled, reply: say("handover.denied", "agent", agent)}
	}
	res, err := holds.ConfirmHeld(hostops.WithBinding(ctx, hostops.Binding{Principal: j.Owner, ChatID: j.WorkerChat}), j.Owner, r.Proposal, r.Digest)
	if err == nil && res.Applied {
		audit(proposals.ActionConfirm, detail)
		record(OutcomeConfirmed, reasonChatConfirmed, 0)
		d := decision{answer: holdApplied, reply: say("handover.approved", "agent", agent)}
		ref := res.Link
		if ref == "" {
			ref = res.ID
		}
		switch {
		case res.OutputResult != "":
			// As for a write of the bot: the chat that asked keeps the result.
			if err := h.svc.RecordOutputResult(context.WithoutCancel(ctx), j.Owner, j.WorkerChat, r.Proposal, res.OutputResult); err != nil {
				h.log.Warn("studio: could not record a confirmed add-on receipt", "job", j.ID)
			}
			d.answer += " Result: " + res.OutputResult
		case ref != "":
			d.answer += " " + ref
			d.reply += " " + ref
		}
		return d
	}
	f := &AddonHoldFailure{Reason: "stale"}
	if err != nil && !errors.As(err, &f) {
		f = &AddonHoldFailure{Reason: "error"}
	}
	audit(proposals.ActionRefuse, "confirm failed ("+f.Reason+"); "+detail)
	record(addontools.OutcomeError, f.Reason, f.Status)
	failed := decision{
		end:    ErrApprovalFailed,
		answer: "The change was not applied: " + ToolReasonMessage(f.Reason, f.Status),
		reply:  say("handover.not_applied", "reason", c.holdReason(v, f.Reason, f.Status)),
	}
	// Neither an error nor an answer that nothing was applied says for sure
	// that the change did not run: the add-on's record does.
	ctx = context.WithoutCancel(ctx)
	unknown := decision{answer: holdUnknown, reply: say("handover.unknown"), end: ErrApprovalFailed}
	after, err := holds.HeldState(ctx, j.Owner, r.Proposal)
	if err != nil {
		return unknown
	}
	switch holdOutcome(after.State) {
	case holdApplied:
		return decision{answer: holdApplied, reply: say("handover.approved", "agent", agent)}
	case holdCancelled:
		return failed
	case holdExpired:
		return decision{answer: holdExpired, reply: say("handover.lapsed"), end: ErrRequestClosed}
	}
	// It was never sent. It is withdrawn before it is called not applied, so
	// that nobody applies it after the worker heard that.
	if after.State == "pending" && h.withdraw(ctx, j.Owner, r.Proposal) {
		return failed
	}
	return unknown
}

// workerHold takes a held write of the worker chat of a handover job. taken is
// false for any other chat, which the caller handles as before.
func (s *Service) workerHold(ctx context.Context, rec session.ChatRecord, p addontools.HeldProposal) (text string, taken bool, err error) {
	h := s.handovers
	// A worker chat is a sub-agent; the bot's own chat is never taken.
	if h == nil || rec.Kind != session.KindSubAgent || rec.AgentID == "" ||
		rec.Origin != session.OriginConnector && rec.Origin != "" {
		return "", false, nil
	}
	j, err := h.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	switch {
	case errors.Is(err, handover.ErrNotFound):
		return "", false, nil
	case err != nil && rec.Origin == "":
		// Not known to be a job: the write waits in the web UI, as for any
		// sub-agent of a web chat.
		h.log.Warn("studio: could not read the handover job of a held write", "chat", rec.ID, "error", err)
		return "", false, nil
	case err != nil:
		h.log.Warn("studio: could not read the handover job of a held write", "chat", rec.ID, "error", err)
		return "", true, h.refuseHold(ctx, rec.Principal, p, errors.New("the job cannot be read"))
	}
	text, err = h.holdForJob(ctx, j, p)
	return text, true, err
}
