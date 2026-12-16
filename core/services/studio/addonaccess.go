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

func (s *Service) SaveChatOutput(ctx context.Context, user, chat, name string, size int64, src io.Reader) (string, error) {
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

// AddonChatFolder is the workspace path of the folder of a chat (Chats/<folder>/),
// for an add-on that saves a file into it (hostops.WorkspaceHost.ChatFolder).
// The folder is made when the chat has none yet; a sub-agent saves into the
// folder of its parent chat, as its file tools do. A chat of another user is
// session.ErrNotFound, and an incognito chat (or a sub-agent of one) keeps no
// file: ErrIncognito.
func (s *Service) AddonChatFolder(ctx context.Context, user, conv string) (string, error) {
	if conv == "" || !s.d.Files.Available() {
		return "", session.ErrNotFound
	}
	rec, err := s.getChatEffective(ctx, principal(user), conv)
	if err != nil {
		return "", err
	}
	if s.chatPrivacy(ctx, rec).Incognito() {
		return "", ErrIncognito
	}
	_, holder, err := s.chatScopes(ctx, rec, false)
	if err != nil {
		return "", err
	}
	owner := userChatActor(rec.Principal, "")
	dir, err := s.mgr.EnsureChatFolder(ctx, owner, holder)
	if err != nil {
		return "", err
	}
	return dir.Path, nil
}

// AnnounceChatFiles tells the clients of a chat that its files changed, so
// the files pane reads them again. It reaches every frontend through the bus.
func (s *Service) AnnounceChatFiles(user, conv string) {
	if conv == "" {
		return
	}
	s.bus.Publish(key(principal(user), conv), session.Event{Kind: session.KindFiles})
}
