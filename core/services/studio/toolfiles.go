package studio

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
)

const keptNoFiles = "The files were not saved: this chat keeps no files."

// toolFilesFolder is the name of the chat folder that holds the files of the
// tools of rec: its own, or its parent's for a sub-agent. It makes the folder,
// and names it, when the chat has none yet.
func (s *Service) toolFilesFolder(ctx context.Context, rec session.ChatRecord) (string, error) {
	_, holder, err := s.chatScopes(ctx, rec, false)
	if err != nil {
		return "", err
	}
	// As the user with no fence: a fenced actor cannot make the chat folder.
	dir, err := s.mgr.EnsureChatFolder(ctx, userChatActor(rec.Principal, ""), holder)
	if err != nil {
		return "", err
	}
	return path.Base(dir.Path), nil
}

// toolFilesDir is the folder of the work folder that holds the files of the
// connector tools.
const toolFilesDir = "tool-files"

// probeFilesKey marks the context of a check of a wait. Its value collects
// what stands for the files of the result.
type probeFilesKey struct{}

// noteProbeFiles records the files of a result for a check of a wait and
// reports whether ctx is one. A check saves nothing: it repeats every interval,
// and each save would give a new path, which reads as a change. The digests
// let a change of a file count as a change of the output.
func noteProbeFiles(ctx context.Context, files []mcpconns.File) bool {
	seen, ok := ctx.Value(probeFilesKey{}).(*strings.Builder)
	if ok {
		for _, f := range files {
			fmt.Fprintf(seen, "%q %x\n", f.Name, sha256.Sum256(f.Data))
		}
	}
	return ok
}

// saveToolFiles saves the files a connector tool returned in the work folder of
// the chat of a, or of its parent for a sub-agent, and returns the lines for
// the model: the path of each file as its tools see it. The files are part of
// the chat's own files, so the file tools the chat has and its write grants do
// not matter; a run that may not call the tool never gets here. The chat folder
// is made when the chat has none yet. The files of one call get a folder of
// their own, so a later call replaces none of them. A file that cannot be
// written is named and does not fail the call: the tool has run.
func (s *Service) saveToolFiles(ctx context.Context, a workspace.Actor, files []mcpconns.File) string {
	const none = "The files were not saved: this chat has no work folder."
	if !privacy.Allows(ctx, privacy.StoreContent) {
		return keptNoFiles
	}
	if !s.workFolderOn() || !s.d.Files.Available() {
		return none
	}
	rec, err := s.getChatEffective(ctx, a.Principal, a.ChatID)
	if err != nil {
		return none
	}
	if s.chatPrivacy(ctx, rec) >= privacy.ZeroRetention {
		return keptNoFiles
	}
	folder, err := s.toolFilesFolder(ctx, rec)
	if err == nil {
		err = s.makeWorkFolder(ctx, a, folder)
	}
	if err != nil {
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
