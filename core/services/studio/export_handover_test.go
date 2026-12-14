package studio

import (
	"context"
	"strings"
	"time"

	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// JoinSenderForTest narrows the grant of a chat by a second sender, as the
// connector manager does when a message joins a running turn.
func (s *Service) JoinSenderForTest(chat string, b connectors.Binding, senderID string, now time.Time) {
	g, _ := s.access.get(chat)
	s.access.set(chat, g.merge(turnGrant{Binding: b.ID, Kind: b.Kind, Senders: []string{senderID}, Direct: true, Paired: b.IsPaired(senderID, now)}))
}

// HandsOverForTest says whether a saved agent started by the chat becomes a
// stored job.
func (s *Service) HandsOverForTest(ctx context.Context, rec session.ChatRecord) bool {
	return s.handsOver(ctx, rec, true)
}

// BusyWithTaskForTest says whether the chat is in the middle of a task.
func (s *Service) BusyWithTaskForTest(ctx context.Context, user, conv string) bool {
	return s.busyWithTask(ctx, principal(user), conv)
}

// BuiltinRefusalForTest is why the built-in tool is not in a sub-agent chat,
// or "" when it is.
func (s *Service) BuiltinRefusalForTest(ctx context.Context, user, conv, name string) string {
	rec, err := s.getChatEffective(ctx, principal(user), conv)
	if err != nil {
		return err.Error()
	}
	for _, b := range s.builtinsFor(ctx, s.chatActorFor(ctx, rec), rec, true) {
		if b.ID == name && !b.OK {
			return b.Reason
		}
	}
	return ""
}

// JobCodesForTest are the codes that a new held write of the binding avoids
// because a job has them.
func (s *Service) JobCodesForTest(ctx context.Context, owner, binding string) map[string]bool {
	return s.handovers.codes(ctx, principal(owner), binding)
}

// DeliverPendingForTest gives the running turn the waiting messages, as the
// harness does before a model request.
func (s *Service) DeliverPendingForTest(user, conv string) {
	if _, settle := s.inputs(workspace.Actor{Principal: principal(user), ChatID: conv})(); settle != nil {
		settle(nil)
	}
}

// GrantCapsForTest are the capabilities of the turn grant of a chat.
func (s *Service) GrantCapsForTest(chat string) []string {
	g, _ := s.access.get(chat)
	return g.Caps
}

// SendHandoverTurnForTest asks for the turn that the job of a worker chat is
// owed, as a pass of the handover host does.
func (s *Service) SendHandoverTurnForTest(ctx context.Context, user, conv, text string) (SendResult, error) {
	return s.sendHandoverTurn(ctx, principal(user), conv, text)
}

// MayHandOverForTest says whether the running turn of a chat may start a saved
// agent.
func (s *Service) MayHandOverForTest(ctx context.Context, user, conv string) bool {
	rec, err := s.getChatEffective(ctx, principal(user), conv)
	return err == nil && s.mayHandOver(ctx, rec)
}

// ExpireGrantForTest drops the grant of a chat, as the end of grantTTL does.
// The lifetime is wall time, which a test cannot advance.
func (s *Service) ExpireGrantForTest(chat string) { s.access.clear(chat) }

// TurnContextForTest is the context that the next turn of a chat gets in front
// of the message, as the tools of the turn build it.
func (s *Service) TurnContextForTest(ctx context.Context, user, conv string) (string, error) {
	rec, err := s.getChatEffective(ctx, principal(user), conv)
	if err != nil {
		return "", err
	}
	x, err := s.chatAccess(ctx, rec)
	if err != nil {
		return "", err
	}
	tt, err := s.chatToolsAll(ctx, x)
	return tt.Context, err
}

// SetHandoverFilesTimeoutForTest changes how long the files of a job may take
// to send, and returns a function that puts the old value back.
func SetHandoverFilesTimeoutForTest(d time.Duration) func() {
	old := handoverFilesTimeout.Swap(int64(d))
	return func() { handoverFilesTimeout.Store(old) }
}

// AnswerForTest records an answer to a request of a job, as the reply path does.
func (h *Handovers) AnswerForTest(ctx context.Context, jobID, code, text, by string) error {
	return h.answer(ctx, jobID, code, text, by)
}

// AskForTest records a question of the worker of a job, as ask_person does.
func (h *Handovers) AskForTest(ctx context.Context, jobID, question string) (string, error) {
	return h.ask(ctx, jobID, question)
}

// ComposeAnswersForTest is the message that gives a worker its answers.
func ComposeAnswersForTest(reqs []handover.Request) string { return composeAnswers(reqs) }

// AnswerHandoverForTest runs the reply path of a handover question on a
// message, with the sentences it would say, and reports whether it took the
// message.
func (c *Connectors) AnswerHandoverForTest(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, v hostmsg.Voice) (string, bool) {
	var said []string
	ok := c.answerHandover(ctx, b, m, func(s string) { said = append(said, s) }, v)
	return strings.Join(said, "\n"), ok
}

// HoldForTest records the held write of the worker of a job, as the tool
// wrapper does.
func (h *Handovers) HoldForTest(ctx context.Context, jobID string, p addontools.HeldProposal) (string, error) {
	j, err := h.o.Store.Get(ctx, jobID)
	if err != nil {
		return "", err
	}
	return h.holdForJob(ctx, j, p)
}

// ParseApprovalForTest reads a message that decides a held write.
func ParseApprovalForTest(text string) (bool, string, bool) { return parseApproval(text) }

// DecideForTest decides a held write of a job, as an allowed sender's answer
// does.
func (h *Handovers) DecideForTest(ctx context.Context, jobID, code string, approve bool, by string) (string, error) {
	return h.decideApproval(ctx, jobID, code, approve, by)
}

// AnswerApprovalForTest runs the answer path of a held write on a message.
func (c *Connectors) AnswerApprovalForTest(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage, v hostmsg.Voice) (string, bool) {
	var said []string
	ok := c.answerApproval(ctx, b, m, func(s string) { said = append(said, s) }, v)
	return strings.Join(said, "\n"), ok
}

// HoldNonceForTest is the part of a button's data that ties it to one change.
func HoldNonceForTest(r handover.Request) string { return holdNonce(r) }

// FindJobCodeForTest returns the ID of the job that a code names, or "".
func FindJobCodeForTest(jobs []handover.Job, code string) string {
	j, _, _ := findJobCode(jobs, code)
	return j.ID
}

// JobsHereForTest returns the jobs that a message in the place of m may be
// about.
func (h *Handovers) JobsHereForTest(ctx context.Context, b connectors.Binding, m contract.ConnectorMessage) []handover.Job {
	return h.jobsHere(ctx, b, m)
}
