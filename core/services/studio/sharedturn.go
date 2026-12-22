package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// SharedTurn is one turn of a shared agent that a paired peer asked for.
type SharedTurn struct {
	// Owner is the account that owns the agent; the turn runs as it.
	Owner   string
	AgentID string
	// ShareID names the share in the chat's origin.
	ShareID string
	Title   string
	// Text is the message of the peer.
	Text string
	// Tools are the tools of the agent that the share exposes, as
	// "addon:<id>", "mcp:<name>" and "skill:<name>". Every other tool of the
	// agent is off for this turn: a share exposes no tool it does not name.
	Tools []string
}

// SharedEvent is what a shared turn tells the caller while it runs.
type SharedEvent struct {
	// Kind is "text", "tool_start", "tool_end" or "error".
	Kind    string
	Text    string // text delta, or the error
	Tool    string // tool name
	Summary string // what the tool was asked to do
	OK      bool   // tool_end
}

// sharedTurnLimit bounds one turn of a shared agent.
const sharedTurnLimit = 15 * time.Minute

// ErrSharedConsent ends a shared turn that needed a person to allow
// something: nobody is there to answer for a peer.
var ErrSharedConsent = errors.New("studio: the agent needs a consent that only its owner can give")

// RunSharedTurn runs one turn of an agent of Owner for a paired peer, in a
// chat of its own that is removed when the turn ends. The tools of the
// agent run on this instance, as the owner, but only the ones the share names;
// a tool that needs a consent ends the turn. emit gets the text and the tool
// calls as they happen.
func (s *Service) RunSharedTurn(ctx context.Context, in SharedTurn, emit func(SharedEvent)) error {
	ag, err := s.ownAgent(ctx, in.Owner, in.AgentID)
	if err != nil {
		return err
	}
	rec, err := s.CreateAs(ctx, in.Owner, CreateInput{Title: in.Title, AgentID: in.AgentID}, Origin{Kind: session.OriginP2P, ID: in.ShareID})
	if err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	defer func() {
		cctx, cancel := context.WithTimeout(bg, finishTimeout)
		defer cancel()
		if err := s.Delete(cctx, in.Owner, rec.ID); err != nil {
			s.log.Warn("studio: could not delete the chat of a shared turn", "chat", rec.ID, "error", err)
		}
	}()
	off := func(have []string, prefix string) []string {
		var out []string
		for _, h := range have {
			if !slices.Contains(in.Tools, prefix+h) {
				out = append(out, h)
			}
		}
		return out
	}
	if err := s.d.Store.SetAddonsOff(ctx, in.Owner, rec.ID, off(ag.Addons, "addon:")); err != nil {
		return err
	}
	if err := s.d.Store.SetMcpOff(ctx, in.Owner, rec.ID, off(ag.MCPServers, "mcp:")); err != nil {
		return err
	}
	if err := s.d.Store.SetSkillsOff(ctx, in.Owner, rec.ID, off(ag.Skills, "skill:")); err != nil {
		return err
	}
	if len(ag.Plugins) > 0 {
		if err := s.d.Store.SetPluginsOff(ctx, in.Owner, rec.ID, slices.Clone(ag.Plugins)); err != nil {
			return err
		}
	}
	events, cancel, err := s.Events(ctx, in.Owner, rec.ID) // before Send: the start must not be missed
	if err != nil {
		return err
	}
	defer cancel()
	stop := func() {
		cctx, c := context.WithTimeout(bg, finishTimeout)
		defer c()
		_ = s.Stop(cctx, in.Owner, rec.ID)
	}
	if _, err := s.SendBackground(ctx, in.Owner, rec.ID, in.Text, nil); err != nil {
		return err
	}
	limit := time.NewTimer(sharedTurnLimit)
	defer limit.Stop()
	for {
		select {
		case <-ctx.Done():
			stop()
			return ctx.Err()
		case <-limit.C:
			stop()
			return fmt.Errorf("studio: the shared turn took longer than %s", sharedTurnLimit)
		case ev, ok := <-events:
			if !ok {
				return errors.New("studio: the events of the shared turn stopped")
			}
			switch ev.Kind {
			case session.KindText:
				emit(SharedEvent{Kind: "text", Text: ev.Text})
			case session.KindToolStart:
				if ev.Tool != nil {
					emit(SharedEvent{Kind: "tool_start", Tool: ev.Tool.Name, Summary: ev.Tool.Summary})
				}
			case session.KindToolEnd:
				if ev.Tool != nil {
					emit(SharedEvent{Kind: "tool_end", Tool: ev.Tool.Name, OK: ev.Tool.OK})
				}
			case session.KindHostExecConsent, session.KindEgressConsent:
				stop()
				emit(SharedEvent{Kind: "error", Text: ErrSharedConsent.Error()})
				return ErrSharedConsent
			case session.KindError:
				if ev.Fatal {
					emit(SharedEvent{Kind: "error", Text: strings.TrimSpace(ev.Text)})
					return errors.New("studio: the shared turn failed")
				}
			case session.KindTurnEnd:
				return nil
			}
		}
	}
}
