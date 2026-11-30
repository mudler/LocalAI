package studio

import (
	"context"
	"fmt"
	"io"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// AddonAccess is what an add-on's workspace operation may reach, for the host
// operations of add-ons (core/services/addons/hostops). conv is the chat the
// add-on call was made for, from the host's binding of the call. A chat's call
// gets the chat's access: fenced to the agent's folder and the chat folder
// when the chat's agent has a folder, so an add-on reaches no more than the
// chat's own file tools. An error (no such chat, a chat of another user, a
// missing folder) refuses the call.
//
// A call that no chat made (conv "": an add-on page, the web interface, the
// OpenAI-compatible route) gets the user's whole home: the person acts with
// their own rights there, as on the Files page.
func (s *Service) AddonAccess(ctx context.Context, user, conv string) (session.Access, error) {
	if conv != "" {
		return s.ChatAccess(ctx, user, conv)
	}
	p := principal(user)
	if err := s.d.Files.EnsureHome(ctx, p); err != nil {
		return session.Access{}, fmt.Errorf("studio: the home of an add-on call: %w", err)
	}
	return s.mgr.PersonAccess(ctx, userChatActor(p, ""))
}

func (s *Service) SaveCommandOutput(ctx context.Context, user, chat, name string, size int64, src io.Reader) (string, error) {
	if chat == "" {
		return "", session.ErrNotFound
	}
	if err := s.refuseIncognito(chat); err != nil {
		return "", err
	}
	x, err := s.ChatAccess(ctx, user, chat)
	if err != nil {
		return "", err
	}
	return s.d.Files.SaveOutput(ctx, x.Actor(), name, size, src)
}

// RecordSSHResult routes a confirmed operation to its original chat. The store
// checks membership, deduplicates and appends under the chat deletion lock.
func (s *Service) RecordSSHResult(ctx context.Context, user, chat, op, result string) error {
	if result == "" || len(result) > 2048 || chat == "" || op == "" {
		return session.ErrInvalid
	}
	return s.d.Store.AppendSSHOnce(ctx, user, chat, op, "addon__ssh__run: confirmed\n"+result)
}
