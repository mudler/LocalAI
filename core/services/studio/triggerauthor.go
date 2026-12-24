package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// author is who set work up when that is not the owner.
type author struct {
	other bool
	name  string
}

// authorOf is who asks in the running turn of the chat, when that is not the
// owner.
func (h *Triggers) authorOf(ctx context.Context, user, chatID string) author {
	rec, err := h.svc.getChatEffective(ctx, principal(user), chatID)
	if err != nil {
		return author{other: true}
	}
	r, ok := h.svc.requesterOf(ctx, rec)
	if !ok || r.Owner {
		return author{}
	}
	return author{other: true, name: r.Name}
}

// keepAuthor leaves t with the author of old while the prompt is the one they
// wrote. An owner who writes another prompt on the page makes it their own.
func keepAuthor(old triggers.Trigger, t *triggers.Trigger) {
	if t.Prompt == old.Prompt {
		t.ByOther, t.ByName = old.ByOther, old.ByName
	}
}

// triggerRequester is who the run of a trigger works for, when rec is such a
// run, or a sub-agent of one, and somebody other than the owner set the
// trigger up. A trigger that cannot be read does not count as the owner's.
func (s *Service) triggerRequester(ctx context.Context, rec session.ChatRecord) (contract.Requester, bool) {
	for range 4 {
		if rec.Origin == session.OriginTrigger {
			break
		}
		if rec.Kind != session.KindSubAgent || rec.ParentID == "" {
			return contract.Requester{}, false
		}
		parent, err := s.getChatRaw(ctx, rec.Principal, rec.ParentID)
		if err != nil {
			return contract.Requester{}, true
		}
		rec = parent
	}
	if rec.Origin != session.OriginTrigger || s.triggers == nil {
		return contract.Requester{}, false
	}
	t, err := s.triggers.o.Store.GetTrigger(ctx, rec.OriginID)
	// A reminder is for the person who set up the watch that keeps it.
	if err == nil && !t.ByOther && t.Reminder != nil && t.Reminder.ParentID != "" {
		t, err = s.triggers.o.Store.GetTrigger(ctx, t.Reminder.ParentID)
	}
	if err != nil {
		return contract.Requester{}, true
	}
	return contract.Requester{Name: t.ByName}, t.ByOther
}
