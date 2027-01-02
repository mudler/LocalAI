package studio

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/hostexec"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// Commands on this machine, chosen for one chat.
//
// An add-on that isolates commands (the Sandbox) replaces the built-in bash in
// every chat. Some work needs the machine itself, for example a tool server
// that drives a program installed on it. An administrator may choose, for one
// chat, that its commands run on this machine instead: the chat then gets the
// built-in bash, with every rule of it (the setting chats_host_exec, the card
// that asks before each command in ask mode, the audit and the label on the
// call). The add-on keeps serving every other chat and every other tool of
// this one.
//
// The choice is kept with the chat (egress.ChatState.HostCommands), never in
// the workspace, so code that runs in the chat cannot change it. It does not
// widen what the built-in bash allows: when the built-in bash cannot serve
// the chat (for example the chat's agent works in one folder), the add-on
// keeps serving and the chat stays isolated.

var (
	// ErrHostCommandsAdmin means only an administrator may run the commands of
	// a chat on this machine.
	ErrHostCommandsAdmin = errors.New("studio: only an administrator can run the commands of a chat on this machine")
	// ErrHostCommandsOff means this server does not run commands on this
	// machine: the setting chats_host_exec is off, or the server cannot.
	ErrHostCommandsOff = errors.New("studio: commands on this machine are off on this server")
	// ErrHostCommandsNoSandbox means no add-on that isolates commands serves
	// the user, so there is nothing to bypass.
	ErrHostCommandsNoSandbox = errors.New("studio: no add-on that isolates commands is installed, so there is nothing to bypass")
	// ErrHostCommandsChat means the chat is not one a person works in: a
	// sub-agent follows its parent, and an unattended run has nobody to allow
	// commands on this machine.
	ErrHostCommandsChat = errors.New("studio: commands on this machine can be chosen only for a chat a person works in")
)

// HostCommandsView is the choice of one chat, as its switch shows it.
type HostCommandsView struct {
	// Available says the switch may be shown: an add-on that isolates commands
	// serves the user. Without one the built-in bash already serves.
	Available bool
	// Allowed says the person may turn it on: an administrator, on a server
	// whose setting chats_host_exec is ask or on.
	Allowed bool
	// Reason says why it is not allowed, or "".
	Reason string
	// Selected is the person's choice, as stored.
	Selected bool
	// Active says the next command runs on this machine because of the choice.
	Active bool
	// Consent is "ask" when each command waits for a yes in the chat.
	Consent string
}

// builtinChatOf is the chat of the registry of built-in tools for rec.
func (s *Service) builtinChatOf(ctx context.Context, rec session.ChatRecord) builtins.Chat {
	return builtins.Chat{Actor: s.chatActorFor(ctx, rec), Origin: rec.Origin, Agent: rec.AgentID != "", AgentID: rec.AgentID, Model: rec.Model,
		SubAgent: rec.Kind == session.KindSubAgent, Admin: s.isAdmin(ctx, rec.Principal), Grants: s.chatGrants(ctx, rec)}
}

// hostCommandsDenied says why a person may not run a chat's commands on this
// machine, or nil.
func (s *Service) hostCommandsDenied(ctx context.Context, user string) error {
	if !s.isAdmin(ctx, user) {
		return ErrHostCommandsAdmin
	}
	if s.d.HostExec == nil || s.hostExecMode() == hostexec.ModeOff || s.d.HostExec.Unavailable() != "" {
		return ErrHostCommandsOff
	}
	return nil
}

// hostBypass says whether the commands of the chat of rec run on this machine
// instead of in the add-on that isolates them. Every condition is decided
// again at each turn and each call, from the chat and the server as they are
// now, so a demotion, a change of the setting or an edit of the chat's agent
// takes effect at once, on every frontend. The isolating add-on serves
// whenever any of them fails.
func (s *Service) hostBypass(ctx context.Context, rec session.ChatRecord) bool {
	rec = s.chatForProfile(ctx, rec)
	if !rec.Egress.HostCommands {
		return false
	}
	if s.hostCommandsDenied(ctx, rec.Principal) != nil {
		return false
	}
	_, ok, _ := s.buildHostBash(ctx, s.builtinChatOf(ctx, rec))
	return ok
}

// SetHostCommands chooses whether the commands of a chat run on this machine.
// Turning it on needs an administrator, a server that runs commands on this
// machine and an add-on that isolates commands (else there is nothing to
// bypass); turning it off needs none of them, so a person can always go back
// to the isolated commands.
func (s *Service) SetHostCommands(ctx context.Context, user, conv string, on bool) error {
	p := principal(user)
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return err
	}
	if rec.Kind == session.KindSubAgent {
		return ErrSubAgentReadOnly
	}
	if on {
		if rec.Origin != "" {
			return ErrHostCommandsChat
		}
		if err := s.checkHostCommandsOn(ctx, p); err != nil {
			return err
		}
	}
	if err := s.d.Store.UpdateEgress(ctx, p, conv, func(st *egress.ChatState) error {
		st.HostCommands = on
		return nil
	}); err != nil {
		return err
	}
	s.publishEgress(p, conv, "")
	return nil
}

// checkHostCommandsOn is the check of turning the choice on.
func (s *Service) checkHostCommandsOn(ctx context.Context, user string) error {
	if err := s.hostCommandsDenied(ctx, user); err != nil {
		return err
	}
	if len(s.commandAddons(ctx, user)) == 0 {
		return ErrHostCommandsNoSandbox
	}
	return nil
}

// HostCommands reads the choice of a chat for its switch.
func (s *Service) HostCommands(ctx context.Context, user, conv string) (HostCommandsView, error) {
	p := principal(user)
	ctx, done := s.executionScope(ctx, p, conv)
	defer done()
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return HostCommandsView{}, err
	}
	v := HostCommandsView{Available: len(s.commandAddons(ctx, p)) > 0, Selected: rec.Egress.HostCommands}
	switch err := s.hostCommandsDenied(ctx, p); {
	case err != nil:
		v.Reason = err.Error()
	case rec.Kind == session.KindSubAgent || rec.Origin != "":
		v.Reason = ErrHostCommandsChat.Error()
	default:
		v.Allowed = true
	}
	v.Active = s.hostBypass(ctx, rec)
	if v.Active && s.hostExecMode() == hostexec.ModeAsk {
		v.Consent = "ask"
	}
	return v, nil
}

// HostCommandsDraft is HostCommands for a chat that does not exist yet: what
// the person may choose before the first message. Nothing is selected.
func (s *Service) HostCommandsDraft(ctx context.Context, user string) HostCommandsView {
	p := principal(user)
	v := HostCommandsView{Available: len(s.commandAddons(ctx, p)) > 0}
	if err := s.hostCommandsDenied(ctx, p); err != nil {
		v.Reason = err.Error()
	} else {
		v.Allowed = true
	}
	return v
}
