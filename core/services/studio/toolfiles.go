package studio

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
)

const (
	keptNoFiles = "The files were not saved: this chat keeps no files."
	cannotWrite = "The files were not saved: the work folder of this chat could not be written."
)

// DefaultToolFilesTotalMB is the most MiB that the files of connector tools
// hold together in one chat, when Deps.ToolFilesTotalMB gives none.
const DefaultToolFilesTotalMB = 1024

// toolFilesFolder is the chat that holds the files of the tools of rec, itself
// or its parent for a sub-agent, and the name of its folder. It makes the
// folder, and names it, when the chat has none yet.
func (s *Service) toolFilesFolder(ctx context.Context, rec session.ChatRecord) (holder, folder string, err error) {
	_, holder, err = s.chatScopes(ctx, rec, false)
	if err != nil {
		return "", "", err
	}
	// As the user with no fence: a fenced actor cannot make the chat folder.
	dir, err := s.mgr.EnsureChatFolder(ctx, userChatActor(rec.Principal, ""), holder)
	if err != nil {
		return "", "", err
	}
	return holder, path.Base(dir.Path), nil
}

// toolFilesDir is the folder of the work folder that holds the files of the
// connector tools.
const toolFilesDir = "tool-files"

// probeFilesKey marks the context of a check of a wait. Its value collects
// what stands for the files of the result.
type probeFilesKey struct{}

// isProbe says whether ctx is that of a check of a wait, which runs with no
// sender behind it.
func isProbe(ctx context.Context) bool {
	_, ok := ctx.Value(probeFilesKey{}).(*strings.Builder)
	return ok
}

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
//
// Each file is a change of the holding chat, as a file that write_file makes,
// and is listed on the card of the call. So the chat shows it as made by a
// tool and not as uploaded by the person, and undoing that change removes the
// one file. A turn that is answered again keeps them, as every changed file.
//
// A messaging chat does not send these files with its answer: the model did
// not write them. attach_file sends one.
//
// The files of one chat together stay within a limit. A file that would pass
// it is not written; its size is checked under the chat's lock, so calls that
// run at once cannot pass it together.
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
	holder, folder, err := s.toolFilesFolder(ctx, rec)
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
	var saved, failed []string
	var made []session.ToolFile
	var over []string // the files past the limit of the chat
	limitMB := DefaultToolFilesTotalMB
	if s.d.ToolFilesTotalMB != nil {
		limitMB = s.d.ToolFilesTotalMB()
	}
	err = s.lockToolFiles(ctx, holder, func() error {
		used, err := s.toolFilesSize(ctx, a.Principal, folder)
		if err != nil {
			return err
		}
		// The folder of the call is made before its first file, as
		// makeWorkFolder makes it: a change set of no chat. The change set of
		// each file then holds that file alone, and can be undone while the
		// others stay.
		user := a
		user.ChatID = ""
		// With the fence kept: only the chat that the change belongs to
		// differs.
		writer := a
		writer.ChatID = holder
		madeDir := false
		for _, f := range files {
			if used+int64(len(f.Data)) > int64(limitMB)<<20 {
				over = append(over, f.Name)
				continue
			}
			if !madeDir {
				if _, err := s.d.Files.Store().Mkdir(ctx, user, strings.TrimSuffix(dir, "/")); err != nil {
					return err
				}
				madeDir = true
			}
			n, err := s.d.Files.Store().Put(ctx, writer, dir+f.Name, bytes.NewReader(f.Data),
				workspace.PutOptions{Title: session.ToolResultTitle + f.Name})
			if err != nil {
				s.log.Warn("studio: could not save a file of a connector tool", "chat", a.ChatID, "error", err)
				failed = append(failed, fmt.Sprintf("The file %s was not saved.", f.Name))
				continue
			}
			used += n.Size
			s.d.Files.Written(ctx, n, a.Principal)
			saved = append(saved, guest+sub+f.Name)
			made = append(made, session.ToolFile{Path: s.d.Files.Rel(a.Principal, n.Path), Rev: n.Rev, Op: session.ToolFileCreated})
		}
		return nil
	})
	if err != nil {
		// Nothing was written yet: each error that ends the save comes before
		// the first file.
		s.log.Warn("studio: could not save the files of a connector tool", "chat", a.ChatID, "error", err)
		return cannotWrite
	}
	if len(over) > 0 {
		subject := "The file " + over[0] + " was"
		if len(over) > 1 {
			subject = "The files " + strings.Join(over, ", ") + " were"
		}
		failed = append(failed, fmt.Sprintf("%s not saved: the files of connector tools in one chat may hold %d MiB together (setting chats_mcp_result_total_mb). Delete files in work/%s to make room.", subject, limitMB, toolFilesDir))
	}
	var lines []string
	if len(saved) > 0 {
		session.SetToolFiles(ctx, made)
		s.bus.Publish(key(a.Principal, a.ChatID), session.Event{Kind: session.KindFiles})
		if holder != a.ChatID {
			s.bus.Publish(key(a.Principal, holder), session.Event{Kind: session.KindFiles})
		}
		lines = append([]string{"Files saved:"}, saved...)
	}
	return strings.Join(append(lines, failed...), "\n")
}

// lockToolFiles runs fn under the lock of the tool files of one chat.
func (s *Service) lockToolFiles(ctx context.Context, chatID string, fn func() error) error {
	if s.d.ToolFilesLock != nil {
		return s.d.ToolFilesLock(ctx, chatID, fn)
	}
	m, _ := s.toolFileLocks.LoadOrStore(chatID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return fn()
}

// toolFilesSize is the size of the live files in the tool-files folder of the
// chat folder, read from the shared store so that every frontend counts the
// same. A deleted file is not listed and does not count.
func (s *Service) toolFilesSize(ctx context.Context, principal, folder string) (int64, error) {
	// As the user: the whole folder counts, whatever this run may reach.
	a := userChatActor(principal, "")
	queue := []string{session.HomePath(principal) + workfiles.Folder(folder) + "/" + toolFilesDir}
	var total int64
	for len(queue) > 0 {
		nodes, err := s.d.Files.Store().List(ctx, a, queue[0])
		queue = queue[1:]
		if errors.Is(err, workspace.ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		for _, n := range nodes {
			if n.Kind == workspace.KindDir {
				queue = append(queue, n.Path)
				continue
			}
			total += n.Size
		}
	}
	return total, nil
}
