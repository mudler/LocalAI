package studio

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/nibharness"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// Errors of the transcript edits.
var (
	// ErrNothingToRegenerate means the chat has no user message to answer again.
	ErrNothingToRegenerate = errors.New("studio: the chat has no message to answer again")
	// ErrNotUserMessage means the entry named for an edit is not a user message.
	ErrNotUserMessage = errors.New("studio: only a message you sent can be edited")
)

// rebuildState makes the resume state of the chat of rec whose transcript was
// cut or copied. A test harness has none: the next turn then replays the end
// of the transcript through the system prompt, as for any chat without a
// state. The files of the messages are named as the chat's tools see them; a
// chat whose access cannot be resolved now keeps the home spelling, which the
// file tools still read.
func (s *Service) rebuildState(ctx context.Context, rec session.ChatRecord, entries []session.Entry) []byte {
	if s.d.Harness != nil {
		return nil
	}
	var place session.Place
	if rec.AgentID != "" || rec.ScopedAgent || rec.Kind == session.KindSubAgent {
		if x, err := s.chatAccess(ctx, rec); err == nil {
			place = x.Place()
		}
	}
	// The next turn sends what the model never got, so the state must not
	// hold it too.
	unsent := map[int64]bool{}
	for _, e := range session.Unsent(entries) {
		unsent[e.Seq] = true
	}
	held := slices.DeleteFunc(slices.Clone(entries), func(e session.Entry) bool { return unsent[e.Seq] })
	state, err := nibharness.TranscriptStateIn(held, place)
	if err != nil {
		s.log.Warn("studio: could not rebuild the model state of a chat", "error", err)
		return nil
	}
	return state
}

// webOnlyLastTurn reports whether the last turn of entries answered on the web
// page alone.
func webOnlyLastTurn(entries []session.Entry) bool {
	if len(entries) == 0 {
		return false
	}
	last := entries[len(entries)-1].Turn
	return slices.ContainsFunc(entries, func(e session.Entry) bool { return e.Turn == last && e.WebOnly })
}

// Regenerate answers the last message of the chat again. The last turn's user
// messages stay; everything the model said after them is removed, and a new
// turn starts. Files that the removed turn changed stay changed.
func (s *Service) Regenerate(ctx context.Context, user, conv string) (SendResult, error) {
	p := principal(user)
	return s.rerun(ctx, p, conv, func(entries []session.Entry) (int64, session.Message, error) {
		last := -1
		for i, entrie := range slices.Backward(entries) {
			if entrie.Role == session.RoleUser {
				last = i
				break
			}
		}
		if last < 0 {
			return 0, session.Message{}, ErrNothingToRegenerate
		}
		// A turn can hold several user messages: the first, and those sent
		// while it ran. They are answered together again, in order.
		first := last
		if turn := entries[last].Turn; turn > 0 {
			for i := last - 1; i >= 0 && entries[i].Turn == turn; i-- {
				if entries[i].Role == session.RoleUser {
					first = i
				}
			}
		}
		// The words, the files and the text read from them go again.
		var (
			texts []string
			msg   session.Message
		)
		for _, e := range entries[first:] {
			if e.Role != session.RoleUser {
				continue
			}
			d := session.DisplayEntry(e)
			if d.Text != "" {
				texts = append(texts, d.Text)
			}
			msg.Note += d.Note
			msg.Attachments = append(msg.Attachments, d.Attachments...)
			if msg.Invoked == nil {
				msg.Invoked = d.Invoked
			}
		}
		msg.Text = strings.Join(texts, "\n\n")
		return entries[first].Seq - 1, msg, nil
	})
}

// Resume goes on with a turn that failed or was interrupted (a restart ended
// it), from where it stopped. The
// transcript stays as it is, with the steps the failed turn finished and the
// reason at its end; the model keeps its own state, so a tool call that has
// its result is not made again and a summary of the context stays. Messages
// that wait for the chat go first, as in any new turn. It does nothing, and
// says so with Started false, when the chat is not at a failed or interrupted turn: another
// click or another window may have resumed it already, and a second run would
// answer the same failure twice.
func (s *Service) Resume(ctx context.Context, user, conv string) (SendResult, error) {
	p := principal(user)
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return SendResult{}, err
	}
	if rec.Kind == session.KindSubAgent {
		return SendResult{}, ErrSubAgentReadOnly
	}
	if err := s.refusePaused(ctx, p, rec.AgentID); err != nil {
		return SendResult{}, err
	}
	unlock := s.lock(key(p, conv))
	defer unlock()
	// A turn of this process that the store already counts as dead (its claim
	// was reaped) may still be unwinding. Its end releases the chat by key, so a
	// resume that started now would be ended by it: wait until it is gone.
	s.mu.Lock()
	_, local := s.runs[key(p, conv)]
	s.mu.Unlock()
	if local {
		return SendResult{}, nil
	}
	info, err := s.d.Store.Turn(ctx, p, conv)
	if err != nil {
		return SendResult{}, err
	}
	if info.Running || (info.Last != store.TurnFailed && info.Last != store.TurnInterrupted) {
		return SendResult{}, nil
	}
	runID := newID()
	if err := s.d.Store.ClaimTurn(ctx, p, conv, runID); err != nil {
		if errors.Is(err, store.ErrTurnRunning) {
			return SendResult{}, nil
		}
		return SendResult{}, err
	}
	if err := s.startClaimed(ctx, p, conv, runID, session.Message{Resume: true}); err != nil {
		return SendResult{}, err
	}
	return SendResult{Started: true}, nil
}

// EditAndRerun replaces the user message with sequence number seq by text,
// removes everything after it and starts a new turn.
func (s *Service) EditAndRerun(ctx context.Context, user, conv string, seq int64, text string) (SendResult, error) {
	if strings.TrimSpace(text) == "" {
		return SendResult{}, fmt.Errorf("%w: empty message", session.ErrInvalid)
	}
	return s.rerun(ctx, principal(user), conv, func(entries []session.Entry) (int64, session.Message, error) {
		for _, e := range entries {
			if e.Seq != seq {
				continue
			}
			if e.Role != session.RoleUser {
				return 0, session.Message{}, ErrNotUserMessage
			}
			// The edit replaces the words; the files of the message stay.
			d := session.DisplayEntry(e)
			return seq - 1, session.Message{Text: text, Note: d.Note, Attachments: d.Attachments, Invoked: d.Invoked}, nil
		}
		return 0, session.Message{}, session.ErrNotFound
	})
}

// rerun cuts the transcript where pick says and runs the message as a new
// turn, all under one turn claim so that nothing starts between the cut and
// the turn.
func (s *Service) rerun(ctx context.Context, p, conv string, pick func([]session.Entry) (keep int64, msg session.Message, err error)) (SendResult, error) {
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return SendResult{}, err
	}
	if rec.Kind == session.KindSubAgent {
		return SendResult{}, ErrSubAgentReadOnly
	}
	// Before the cut: a refused run must leave the transcript whole.
	if err := s.refusePaused(ctx, p, rec.AgentID); err != nil {
		return SendResult{}, err
	}
	unlock := s.lock(key(p, conv))
	defer unlock()
	prev, err := s.d.Store.Turn(ctx, p, conv)
	if err != nil {
		return SendResult{}, err
	}
	runID := newID()
	if err := s.d.Store.ClaimTurn(ctx, p, conv, runID); err != nil {
		if errors.Is(err, store.ErrTurnRunning) {
			return SendResult{}, ErrChatBusy
		}
		return SendResult{}, err
	}
	msg, err := s.cut(ctx, p, conv, pick)
	if err != nil {
		if rerr := s.releaseTurn(ctx, p, conv, runID, prev.Last); rerr != nil {
			s.log.Warn("studio: could not release the claim after a failed cut", "chat", conv, "error", rerr)
		}
		return SendResult{}, err
	}
	s.recommand(ctx, p, rec, &msg)
	if err := s.startTurn(ctx, p, conv, runID, msg, carried{unknown: true, to: msg.To}); err != nil {
		return SendResult{}, err
	}
	return SendResult{Started: true}, nil
}

// recommand gives a message that runs again the instructions of the command it
// was sent with. A skill or an agent that is gone leaves the message plain; the
// chip stays, as it was what the person sent.
func (s *Service) recommand(ctx context.Context, p string, rec session.ChatRecord, msg *session.Message) {
	if msg.Invoked == nil {
		return
	}
	cmd := Command{Skill: msg.Invoked.Name}
	if msg.Invoked.Kind == session.InvokeAgent {
		cmd = Command{Agent: msg.Invoked.ID}
	}
	directive, _, err := s.commandMessage(ctx, p, rec, msg.Text, cmd)
	if err != nil {
		s.log.Info("studio: the command of a message that runs again is gone", "chat", rec.ID, "error", err)
		return
	}
	msg.Directive = directive
}

// cut removes the entries pick names and rebuilds the model state from those
// that stay. It returns the message to run.
func (s *Service) cut(ctx context.Context, p, conv string, pick func([]session.Entry) (int64, session.Message, error)) (session.Message, error) {
	entries, err := s.d.Store.Entries(ctx, conv, 0, 0)
	if err != nil {
		return session.Message{}, err
	}
	keep, msg, err := pick(entries)
	if err != nil {
		return session.Message{}, err
	}
	// Before the cut, so that a failure here removes nothing.
	if err := s.dropSubAgentTraces(ctx, p, conv, spawnedAfter(entries, keep)); err != nil {
		return session.Message{}, err
	}
	if err := s.d.Store.TruncateEntries(ctx, p, conv, keep); err != nil {
		return session.Message{}, err
	}
	// Work that was typed at the web UI is done again for the web UI.
	if slices.ContainsFunc(entries, func(e session.Entry) bool { return e.Seq > keep && e.WebOnly }) {
		msg.To = webOnly()
	}
	var kept []session.Entry
	for _, e := range entries {
		if e.Seq <= keep {
			kept = append(kept, e)
		}
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return session.Message{}, err
	}
	rec.HarnessState, rec.Updated = s.rebuildState(ctx, rec, kept), time.Now().UTC()
	if err := s.d.Store.UpdateChat(ctx, rec); err != nil {
		return session.Message{}, err
	}
	return msg, nil
}

// spawnedAfter selects the sub-agents started in the turns that a cut after
// seq keep removes or cuts into, the turns whose trace the store drops too.
func spawnedAfter(entries []session.Entry, keep int64) func(session.ChatRecord) bool {
	left, first := false, 0
	for _, e := range entries {
		switch {
		case e.Seq <= keep:
			left = true
		case e.Turn > 0 && (first == 0 || e.Turn < first):
			first = e.Turn
		}
	}
	return func(k session.ChatRecord) bool {
		return !left || first > 0 && k.ParentTurn >= first
	}
}

// Fork copies the chat up to and including the entry with sequence number
// upTo into a new chat, which has the same model, settings and switches. With
// upTo 0 the whole transcript is copied. The new chat has no folder and no
// pending messages; the next message starts it.
func (s *Service) Fork(ctx context.Context, user, conv string, upTo int64, title string) (session.ChatRecord, error) {
	if err := s.refuseIncognito(conv); err != nil {
		// A fork would be a kept copy of the incognito chat.
		return session.ChatRecord{}, err
	}
	p := principal(user)
	// The stored record: the fork copies what the chat chose, never the tools
	// its project attaches (the fork reads those from the project itself).
	src, err := s.getChatRaw(ctx, p, conv)
	if err != nil {
		return session.ChatRecord{}, err
	}
	// A chat of a project agent is not copied while its project is not
	// available: the copy would be a chat of that agent made without the check
	// every new chat of it gets.
	if _, _, err := s.chatScopes(ctx, src, false); errors.Is(err, ErrProjectUnavailable) {
		return session.ChatRecord{}, err
	}
	entries, err := s.d.Store.Entries(ctx, conv, 0, 0)
	if err != nil {
		return session.ChatRecord{}, err
	}
	var kept []session.Entry
	for _, e := range entries {
		if (upTo == 0 || e.Seq <= upTo) && e.Role != session.RoleCheckpoint && e.Role != session.RoleGoal && e.Role != session.RoleFailure && !session.DisplayOnly(e.Role) {
			if e.Addon != nil && len(e.Addon.Actions) > 0 {
				// The actions belong to the source chat: a copy cannot answer
				// them.
				m := *e.Addon
				m.Actions = nil
				e.Addon = &m
			}
			kept = append(kept, e)
		}
	}
	if upTo > 0 && len(kept) == 0 {
		return session.ChatRecord{}, session.ErrNotFound
	}
	if title = session.CleanTitle(title); title == "" {
		title = session.CleanTitle(src.Title + " (fork)")
	}
	now := time.Now().UTC()
	rec := session.ChatRecord{
		ID: newID(), Principal: p, Title: title, Created: now, Updated: now, Kind: session.KindChat,
		Model: src.Model, AgentID: src.AgentID, Assistant: src.Assistant, Settings: src.Settings,
		Egress: forkEgress(src.Egress),
		// The fork of a fenced chat is fenced: the mark keeps it from the
		// whole home if its agent is deleted later.
		ScopedAgent: src.ScopedAgent || s.chatFenced(ctx, src),
		// A limit, not a link: the fork keeps it whatever the project says.
		Collections: slices.Clone(src.Collections),
	}
	// The fork stays in the project of its source and reads the same pulled
	// projects, unless the source is fenced: a stale project of a fenced chat
	// is not carried on.
	if !s.chatFenced(ctx, src) {
		rec.ProjectID = src.ProjectID
		rec.PulledProjects = slices.Clone(src.PulledProjects)
	} else if pag, ok, err := s.projectAgentOf(ctx, src); err != nil {
		return session.ChatRecord{}, err
	} else if ok && pag.ID == src.AgentID {
		// The chat of a project agent belongs to the project of its agent,
		// from the record of the agent and never from the record of the
		// source, so the fork is listed and counted with the project.
		rec.ProjectID = pag.ProjectID
	}
	if err := s.d.Store.CreateChat(ctx, rec); err != nil {
		return session.ChatRecord{}, err
	}
	fail := func(err error) (session.ChatRecord, error) {
		_ = s.d.Store.DeleteChat(ctx, p, rec.ID) // no half-copied chat is left behind
		return session.ChatRecord{}, err
	}
	for _, e := range kept {
		if rec.Turns < e.Turn {
			rec.Turns = e.Turn
		}
		if _, err := s.d.Store.AppendEntry(ctx, rec.ID, e); err != nil {
			return fail(err)
		}
	}
	for _, set := range []struct {
		off []string
		fn  func(context.Context, string, string, []string) error
	}{
		{src.SkillsOff, s.d.Store.SetSkillsOff}, {src.AddonsOff, s.d.Store.SetAddonsOff}, {src.McpOff, s.d.Store.SetMcpOff}, {src.PluginsOff, s.d.Store.SetPluginsOff},
		{src.BuiltinsOff, s.d.Store.SetBuiltinsOff}, {src.BuiltinsOn, s.d.Store.SetBuiltinsOn},
	} {
		if len(set.off) == 0 {
			continue
		}
		if err := set.fn(ctx, p, rec.ID, set.off); err != nil {
			return fail(err)
		}
	}
	if len(src.Connections) > 0 {
		if err := s.d.Store.SetConnections(ctx, p, rec.ID, src.Connections); err != nil {
			return fail(err)
		}
	}
	rec.HarnessState = s.rebuildState(ctx, rec, kept)
	if err := s.d.Store.UpdateChat(ctx, rec); err != nil {
		return fail(err)
	}
	return s.getChatEffective(ctx, p, rec.ID)
}
