package studio

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// handoverCodeWord is a message that starts with a code: "#K7QD", then the
// answer. A code of another length, or a word stuck to it, is no code.
var handoverCodeWord = regexp.MustCompile(`(?s)^#([A-Za-z0-9]{4})(?:\s+(.*))?$`)

// stripQuote drops the leading lines that start with "> " or are just ">": a platform that
// quotes the message a person replies to puts its text first. It is used only
// when the message is a reply.
func stripQuote(text string) string {
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) && (strings.HasPrefix(lines[i], "> ") || strings.TrimRight(lines[i], " \t\r") == ">") {
		i++
	}
	return strings.Join(lines[i:], "\n")
}

// approvalCodeWord is "approve CODE" or "deny CODE". "deny" is not a word of
// ParseReply, so it is matched here.
var approvalCodeWord = regexp.MustCompile(`(?i)^(approve|deny)\s+#?([A-Za-z0-9]{4})\s*[.!]*$`)

// parseApproval reads a message that decides a held write: "approve CODE",
// "deny CODE", or a word of ParseReply followed by a code. A word without a
// code decides nothing.
func parseApproval(text string) (approve bool, code string, ok bool) {
	text = strings.TrimSpace(text)
	if g := approvalCodeWord.FindStringSubmatch(text); g != nil {
		return strings.EqualFold(g[1], "approve"), strings.ToUpper(g[2]), true
	}
	verb, code, ok := ParseReply(text)
	if !ok || code == "" {
		return false, "", false
	}
	return verb == "confirm", code, true
}

// answerHandover takes a message that answers a question of a worker (a
// handover job): a reply to the message that asked it, a thread under that
// message, or a message that starts with the code of the question or of the
// job. It only writes the answer to the job; the leader gives it to the worker,
// so no turn starts here and the model never reads the message. It reports
// whether it took the message; any other message goes to the bot. The answer
// is the person's own words and is not logged.
func (c *Connectors) answerHandover(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, say func(string), v hostmsg.Voice) bool {
	h := c.svc.handovers
	if h == nil || m.SenderID == "" || m.Chat == "" || len(m.Media) > 0 {
		return false
	}
	text := strings.TrimSpace(m.Text)
	if m.ReplyTo != "" {
		text = strings.TrimSpace(stripQuote(text))
	}
	code, rest, hasCode := "", "", false
	if g := handoverCodeWord.FindStringSubmatch(text); g != nil {
		code, rest, hasCode = g[1], strings.TrimSpace(g[2]), true
	}
	if m.ReplyTo == "" && m.Thread == "" && !hasCode {
		return false
	}
	all := h.jobsHere(ctx, b, m)
	if len(all) == 0 {
		return false
	}
	// A code finds only a job that is not over.
	jobs := slices.DeleteFunc(slices.Clone(all), func(j handover.Job) bool { return j.State.Final() })
	now := h.o.Clock()
	var (
		job  handover.Job
		req  handover.Request
		body string
	)
	if j, posted, ok := repliedJob(all, m); ok {
		job, body = j, text
		// A message of the job that asked no question (a notice, a file) is
		// not a question to answer.
		i := slices.IndexFunc(job.Requests, func(r handover.Request) bool { return r.Code == posted.Request })
		if posted.Request == "" || i < 0 {
			return false
		}
		req = job.Requests[i]
		// A held write is not answered with words: the answer path for it is
		// its own.
		if req.Kind != requestQuestion {
			return false
		}
		if job.State.Final() {
			// The job ended with the question still open: say it no longer waits.
			if req.Status != handover.RequestOpen && req.Status != handover.RequestAnswering {
				return false
			}
			return h.reply(ctx, c, b, m, job, req, body, say, v, true)
		}
		// An answered question is not "closed": the next line of the person
		// may be for the bot. Only a question that ran out of time is.
		if req.Status != handover.RequestOpen {
			return false
		}
		if hasCode && (strings.EqualFold(code, req.Code) || strings.EqualFold(code, job.Code)) {
			body = rest
		}
		return h.reply(ctx, c, b, m, job, req, body, say, v, !waiting(req, now))
	}
	if !hasCode || rest == "" {
		return false
	}
	type pick struct {
		job handover.Job
		req handover.Request
	}
	var picks []pick
	for _, j := range jobs {
		qs := openQuestions(j, now)
		for _, q := range qs {
			if strings.EqualFold(q.Code, code) {
				picks = append(picks, pick{j, q})
			}
		}
		// A job code stands for the oldest question of the job, unless that
		// one was counted by its own code already.
		if len(qs) > 0 && strings.EqualFold(j.Code, code) && !slices.ContainsFunc(picks, func(p pick) bool { return p.job.ID == j.ID && p.req.Code == qs[0].Code }) {
			picks = append(picks, pick{j, qs[0]})
		}
	}
	switch {
	case len(picks) == 0:
		return false
	case len(picks) > 1:
		// The uniqueness of a code is read and then written, so two open
		// requests may have one: guess nothing.
		if !slices.ContainsFunc(picks, func(p pick) bool { return mayAnswerHandover(b, m, p.job, now) }) {
			say(v.T("handover.no_right"))
			return true
		}
		say(v.T("handover.ambiguous", "code", strings.ToUpper(code)))
		return true
	}
	return h.reply(ctx, c, b, m, picks[0].job, picks[0].req, rest, say, v, false)
}

// reply writes the answer for a request that was picked, or says why not.
func (h *Handovers) reply(ctx context.Context, c *Connectors, b connectors.Binding, m contract.ConnectorMessage, j handover.Job, r handover.Request, body string, say func(string), v hostmsg.Voice, closed bool) bool {
	if body == "" && !closed {
		// Nothing was said after the quote: it is no answer.
		return false
	}
	if !mayAnswerHandover(b, m, j, h.o.Clock()) {
		say(v.T("handover.no_right"))
		return true
	}
	if closed {
		say(v.T("handover.closed"))
		return true
	}
	switch err := h.answer(ctx, j.ID, r.Code, body, m.SenderID); {
	case err == nil:
		say(v.T("handover.answered", "agent", cutRunes(flatten(j.AgentName), handoverAgentRunes), "code", r.Code))
	case errors.Is(err, ErrRequestClosed) || errors.Is(err, handover.ErrNotFound):
		say(v.T("handover.closed"))
	default:
		c.log.Warn("studio: could not record the answer to a handover question", "job", j.ID, "error", err)
		say(v.T("unavailable"))
	}
	return true
}

// jobsHere are the jobs (also those that ended with a notice to send) of the binding's owner that were started in
// the place of m: the same chat, and the thread of the job or the thread of
// one of its messages.
func (h *Handovers) jobsHere(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage) []handover.Job {
	all, err := h.o.Store.Working(ctx)
	if err != nil {
		h.log.Warn("studio: could not list the handover jobs for a reply", "error", err)
		return nil
	}
	return slices.DeleteFunc(all, func(j handover.Job) bool {
		return j.Owner != principal(b.Owner) || j.Route.Binding != b.ID || j.Route.Chat != m.Chat ||
			m.Thread != j.Route.Thread && !slices.ContainsFunc(j.Messages, func(p handover.Posted) bool { return p.ID == m.Thread })
	})
}

// repliedJob finds the message of a job that m replies to, or sits under as a
// thread.
func repliedJob(jobs []handover.Job, m contract.ConnectorMessage) (handover.Job, handover.Posted, bool) {
	for _, id := range []string{m.ReplyTo, m.Thread} {
		if id == "" {
			continue
		}
		for _, j := range jobs {
			if i := slices.IndexFunc(j.Messages, func(p handover.Posted) bool { return p.ID == id }); i >= 0 {
				return j, j.Messages[i], true
			}
		}
	}
	return handover.Job{}, handover.Posted{}, false
}

// waiting tells whether a request is still open at now.
func waiting(r handover.Request, now time.Time) bool {
	return r.Status == handover.RequestOpen && (r.Expires.IsZero() || now.Before(r.Expires))
}

// openQuestions are the questions of a job that wait for a person and have not
// expired, oldest first.
func openQuestions(j handover.Job, now time.Time) []handover.Request {
	var out []handover.Request
	for _, r := range j.Requests {
		if r.Kind == requestQuestion && waiting(r, now) {
			out = append(out, r)
		}
	}
	return out
}

// mayAnswerHandover tells whether the sender of m may answer for the job: the
// person who started it while still paired, or an account the owner marked as
// themselves.
func mayAnswerHandover(b connectors.Binding, m contract.ConnectorMessage, j handover.Job, now time.Time) bool {
	return m.SenderID != "" && (m.SenderID == j.Sender.ID && b.IsPaired(m.SenderID, now) || b.IsMe(m.SenderID, now))
}
