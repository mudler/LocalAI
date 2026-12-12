package studio

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
)

// toolFilesDir is the folder of the work folder that holds the files of the
// connector tools.
const toolFilesDir = "tool-files"

// saveToolFiles saves the files a connector tool returned in the work folder of
// the chat of a, or of its parent for a sub-agent, and returns the lines for
// the model: the path of each file as its tools see it. The files of one call
// get a folder of their own, so a later call replaces none of them. A file that
// cannot be written is named and does not fail the call: the tool has run.
func (s *Service) saveToolFiles(ctx context.Context, a workspace.Actor, files []mcpconns.File) string {
	if !privacy.Allows(ctx, privacy.StoreContent) {
		return "The files were not saved: this chat keeps no files."
	}
	folder, _ := s.workFolderOf(ctx, a)
	if folder == "" {
		folder = s.parentFolder(ctx, a)
	}
	if folder == "" {
		return "The files were not saved: this chat has no work folder."
	}
	if err := s.makeWorkFolder(ctx, a, folder); err != nil {
		s.log.Warn("studio: could not make the chat's work folder", "chat", a.ChatID, "error", err)
		return "The files were not saved: the work folder of this chat could not be made."
	}
	var id [4]byte
	_, _ = rand.Read(id[:]) // never fails
	sub := toolFilesDir + "/" + hex.EncodeToString(id[:]) + "/"
	dir := session.HomePath(a.Principal) + workfiles.Folder(folder) + "/" + sub
	guest := workfiles.GuestFolder(folder)
	if workspace.HasFence(a) {
		guest = workfiles.ChatGuestFolder
	}
	// As makeWorkFolder: a change set of no chat, with the fence kept.
	user := a
	user.ChatID = ""
	var saved, failed []string
	for _, f := range files {
		n, err := s.d.Files.Store().Put(ctx, user, dir+f.Name, bytes.NewReader(f.Data), workspace.PutOptions{})
		if err != nil {
			s.log.Warn("studio: could not save a file of a connector tool", "chat", a.ChatID, "error", err)
			failed = append(failed, fmt.Sprintf("The file %s was not saved.", f.Name))
			continue
		}
		s.d.Files.Written(ctx, n, a.Principal)
		saved = append(saved, guest+sub+f.Name)
	}
	var lines []string
	if len(saved) > 0 {
		s.bus.Publish(key(a.Principal, a.ChatID), session.Event{Kind: session.KindFiles})
		lines = append([]string{"Files saved:"}, saved...)
	}
	return strings.Join(append(lines, failed...), "\n")
}
