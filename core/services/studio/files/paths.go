package files

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/workfiles"
)

// OIDCGroupPrincipal returns the workspace group principal for an OIDC group
// name. The name is canonicalised to lower case (matching how groups are
// stored on the user at sign-in), so a group recorded before that
// canonicalisation still resolves to the same principal.
func OIDCGroupPrincipal(name string) string {
	return "oidc-group:" + strings.ToLower(strings.TrimSpace(name))
}

// Actor returns the actor that acts for a user. Every user is in the
// EveryoneGroup, so a grant to that group reaches them all. External groups
// (e.g. OIDC groups) are included when a groups resolver is configured.
func (s *Service) Actor(principal string) workspace.Actor {
	groups := []string{EveryoneGroup}
	if s != nil && s.groupsFor != nil {
		groups = append(groups, s.groupsFor(principal)...)
	}
	return workspace.Actor{Principal: principal, Groups: groups}
}

// UserActor is the actor of a user outside a chat: the principal in the
// EveryoneGroup.
func UserActor(principal string) workspace.Actor {
	return workspace.Actor{Principal: principal, Groups: []string{EveryoneGroup}}
}

// Abs turns a path inside the user's home ("/" is the home) into the
// workspace path. A path that names a parent, a bad name or a control
// character is workspace.ErrBadName, so a user can never name a path outside
// their own home.
func (s *Service) Abs(principal, rel string) (string, error) {
	if !validPrincipal(principal) {
		return "", workspace.ErrBadName
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}
	segs, err := workspace.SplitPath(rel)
	if err != nil {
		return "", err
	}
	return session.HomePath(principal) + strings.TrimSuffix(workspace.JoinPath(segs), "/"), nil
}

// Rel turns a workspace path into a path inside the user's home. A path
// outside the home gives "".
func (s *Service) Rel(principal, abs string) string {
	home := session.HomePath(principal)
	switch {
	case abs == home:
		return "/"
	case strings.HasPrefix(abs, home+"/"):
		return strings.TrimPrefix(abs, home)
	}
	return ""
}

// What a managed path holds (see Managed).
const (
	ManagedSettings = "localai"  // LocalAI/ and the settings files in it
	ManagedChats    = "chats"    // Chats/, one folder per chat
	ManagedMemory   = "memory"   // Memory/, the memory notes
	ManagedPages    = "pages"    // pages/, one folder per page
	ManagedSkills   = "skills"   // .skills/, one folder per personal skill
	ManagedProjects = "projects" // Projects/, one folder per project

	// ManagedProjectSkills is the skills folder of one project,
	// Projects/<project>/skills.
	ManagedProjectSkills = "project-skills"
)

// projectsDir is the folder of the home that holds one folder per project.
const projectsDir = "Projects"

// Managed says whether LocalAI manages a path inside the home: ManagedSettings
// for LocalAI/ and what is in it, and for the folders Chats/, Memory/, pages/
// and .skills/ themselves (not what is in them) ManagedChats, ManagedMemory,
// ManagedPages and ManagedSkills. It says "" for the user's own files. The
// Files page marks these paths and asks before the settings are deleted or
// moved. It only describes: it never refuses an operation.
//
// workfiles.Managed is the one list of these folders, and the rules of
// sharing and moving use it. Managed only gives a label to a path of that list,
// so the Files page cannot mark a folder that sharing treats as the user's own.
//
// Projects/ is the one exception: it is only a label. A project folder can be
// shared and moved like any of the user's own folders, so Projects is not in
// workfiles.Managed and nothing but this label (exact path, not what is in the
// folder) marks it.
func Managed(rel string) string {
	if rel == "/"+projectsDir {
		return ManagedProjects
	}
	if !workfiles.Managed(rel) {
		return ""
	}
	switch {
	case rel == "/"+workfiles.SettingsDir || strings.HasPrefix(rel, "/"+workfiles.SettingsDir+"/"):
		return ManagedSettings
	case rel == "/"+workfiles.ChatsDir:
		return ManagedChats
	case rel == "/"+workfiles.MemoryDir:
		return ManagedMemory
	case rel == "/"+workfiles.PagesDir:
		return ManagedPages
	case rel == "/"+workfiles.SkillsDir:
		return ManagedSkills
	case isProjectSkillsDir(rel):
		return ManagedProjectSkills
	}
	return ""
}

// TrashEntry is a deletion that can be undone.
type TrashEntry struct {
	Rev   int64
	Title string
	At    time.Time
	// Paths are what the change set deleted, inside the home. A folder is one
	// path; its files are not listed.
	Paths []string
	// Files, Dirs and Bytes say what deleting the entry for good would remove:
	// the files and the folders (a folder with its content counts once for
	// itself and once for each item in it) and the size of the files.
	Files int
	Dirs  int
	Bytes int64
}

// Trash lists the deletions in the user's home that nobody has undone, newest
// first. Restoring one is Undo of its revision.
func (s *Service) Trash(ctx context.Context, principal string, limit int) ([]TrashEntry, error) {
	entries, err := s.indexedTrash(ctx, principal, 0, limit)
	if errors.Is(err, workspace.ErrTrashIndexNotReady) {
		entries, err = s.legacyTrash(ctx, principal, limit)
	}
	if err == nil {
		s.sizeTrash(ctx, principal, entries)
	}
	return entries, err
}

func (s *Service) trashReader(principal string) (workspace.TrashReader, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	if !validPrincipal(principal) {
		return nil, workspace.ErrBadName
	}
	r, ok := s.ws.(workspace.TrashReader)
	if !ok {
		return nil, workspace.ErrTrashIndexNotReady
	}
	return r, nil
}

func (s *Service) TrashCount(ctx context.Context, principal string) (int64, error) {
	r, err := s.trashReader(principal)
	if err != nil {
		return 0, err
	}
	count, err := r.TrashCount(ctx, s.Actor(principal), session.HomePath(principal))
	// Homes are provisioned lazily. A missing (or unreadable) home has no
	// visible entries; reading the badge must not create it or grant access.
	if errors.Is(err, workspace.ErrNotFound) {
		return 0, nil
	}
	return count, err
}

func (s *Service) indexedTrash(ctx context.Context, principal string, before int64, limit int) ([]TrashEntry, error) {
	r, err := s.trashReader(principal)
	if err != nil {
		return nil, err
	}
	changes, err := r.TrashEntries(ctx, s.Actor(principal), session.HomePath(principal), before, limit)
	if err != nil {
		return nil, err
	}
	return s.trashEntries(principal, changes, nil, limit), nil
}

const MaxTrashPage = 500

// TrashPage uses one extra visible revision to distinguish a full final page.
func (s *Service) TrashPage(ctx context.Context, principal string, before int64, limit int) ([]TrashEntry, *int64, error) {
	if before < 0 || limit < 1 || limit > MaxTrashPage {
		return nil, nil, workspace.ErrInvalid
	}
	page, err := s.indexedTrash(ctx, principal, before, limit+1)
	if errors.Is(err, workspace.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(page) > limit {
		return page[:limit], &page[limit-1].Rev, nil
	}
	return page, nil, nil
}

func (s *Service) legacyTrash(ctx context.Context, principal string, limit int) ([]TrashEntry, error) {
	home := session.HomePath(principal)
	hist, err := s.ws.History(ctx, s.Actor(principal), workspace.HistoryQuery{Path: home, Limit: 1000})
	if err != nil {
		return nil, err
	}
	undone := map[int64]bool{}
	for _, cs := range hist {
		if cs.Undoes != 0 {
			undone[cs.Undoes] = true
		}
	}
	return s.trashEntries(principal, hist, undone, limit), nil
}

func (s *Service) trashEntries(principal string, hist []workspace.ChangeSet, undone map[int64]bool, limit int) []TrashEntry {
	home := session.HomePath(principal)
	var out []TrashEntry
	for _, cs := range hist {
		if cs.Kind == workspace.ChangeUndo || undone[cs.Rev] {
			continue
		}
		var gone []string
		for _, op := range cs.Ops {
			if op.Kind == workspace.OpDelete {
				if rel := s.Rel(principal, op.OldPath); rel != "" {
					gone = append(gone, rel)
				}
			}
		}
		gone = topLevel(gone)
		if len(gone) == 0 {
			continue
		}
		// The stored title names the deleted path in full, with the home of the
		// user. The Trash is shown to that user, so it reads relative to the home.
		title := strings.ReplaceAll(cs.Title, home, "")
		out = append(out, TrashEntry{Rev: cs.Rev, Title: title, At: cs.CreatedAt, Paths: gone})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// sizeTrash fills in what each entry would remove. A store that cannot count
// leaves the sizes at zero.
func (s *Service) sizeTrash(ctx context.Context, principal string, entries []TrashEntry) {
	pg, ok := s.ws.(workspace.Purger)
	if !ok || len(entries) == 0 {
		return
	}
	revs := make([]int64, len(entries))
	for i, e := range entries {
		revs[i] = e.Rev
	}
	res, err := pg.Purge(ctx, s.Actor(principal), session.HomePath(principal), revs, true)
	if err != nil {
		return
	}
	for i := range entries {
		c := res.ByRev[entries[i].Rev]
		entries[i].Files, entries[i].Dirs, entries[i].Bytes = c.Files, c.Dirs, c.Bytes
	}
}

// ErrNoPurge means the workspace store cannot delete for good.
var ErrNoPurge = errors.New("the workspace cannot empty the Trash")

// purger returns the store as a Purger.
func (s *Service) purger() (workspace.Purger, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	pg, ok := s.ws.(workspace.Purger)
	if !ok {
		return nil, ErrNoPurge
	}
	return pg, nil
}

// EmptyTrash removes everything in the user's Trash for good. With dryRun it
// only counts. It is every deleted item in the home, including
// the ones that the list leaves out because it is limited. It is a user's
// action: the agent tools do not reach it.
func (s *Service) EmptyTrash(ctx context.Context, principal string, dryRun bool) (workspace.PurgeCount, error) {
	pg, err := s.purger()
	if err != nil {
		return workspace.PurgeCount{}, err
	}
	res, err := pg.PurgeAll(ctx, s.Actor(principal), session.HomePath(principal), dryRun)
	if err == nil && !dryRun {
		s.purged(ctx, session.HomePath(principal))
	}
	return res.PurgeCount, err
}

// PurgeTrashEntry deletes one entry of the user's Trash for good. A revision
// that is not in the user's Trash is workspace.ErrNotFound. It is a user's
// action: the agent tools do not reach it.
func (s *Service) PurgeTrashEntry(ctx context.Context, principal string, rev int64) (workspace.PurgeCount, error) {
	pg, err := s.purger()
	if err != nil {
		return workspace.PurgeCount{}, err
	}
	if err := s.checkTrashRevision(ctx, principal, rev); err != nil {
		return workspace.PurgeCount{}, err
	}
	res, err := pg.Purge(ctx, s.Actor(principal), session.HomePath(principal), []int64{rev}, false)
	if err == nil {
		s.purged(ctx, session.HomePath(principal))
	}
	return res.PurgeCount, err
}

// checkTrashRevision asks for just the requested revision or its predecessor.
// A migration-era store can still honor the existing DELETE contract.
func (s *Service) checkTrashRevision(ctx context.Context, principal string, rev int64) error {
	if rev <= 0 || !validPrincipal(principal) {
		return workspace.ErrInvalid
	}
	before := int64(0)
	if rev < math.MaxInt64 {
		before = rev + 1
	}
	entries, err := s.indexedTrash(ctx, principal, before, 1)
	if errors.Is(err, workspace.ErrTrashIndexNotReady) {
		entries, err = s.legacyTrash(ctx, principal, 0)
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(entries, func(e TrashEntry) bool { return e.Rev == rev }) {
		return workspace.ErrNotFound
	}
	return nil
}

// TrashPreview never uses a cached count or a page to estimate what would go.
func (s *Service) TrashPreview(ctx context.Context, principal string, rev int64) (workspace.PurgeCount, error) {
	if !validPrincipal(principal) || rev < 0 {
		return workspace.PurgeCount{}, workspace.ErrInvalid
	}
	if rev == 0 {
		return s.EmptyTrash(ctx, principal, true)
	}
	pg, err := s.purger()
	if err != nil {
		return workspace.PurgeCount{}, err
	}
	res, err := pg.Purge(ctx, s.Actor(principal), session.HomePath(principal), []int64{rev}, true)
	if err == nil && res.Files == 0 && res.Dirs == 0 {
		return workspace.PurgeCount{}, workspace.ErrNotFound
	}
	return res.PurgeCount, err
}

// topLevel drops every path that lies under another path of the list.
func topLevel(paths []string) []string {
	sort.Strings(paths)
	var out []string
	for _, p := range paths {
		if n := len(out); n > 0 && (p == out[n-1] || strings.HasPrefix(p, out[n-1]+"/")) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// isProjectSkillsDir says whether rel is exactly Projects/<project>/skills.
func isProjectSkillsDir(rel string) bool {
	segs := strings.Split(strings.Trim(rel, "/"), "/")
	return len(segs) == 3 && strings.EqualFold(segs[0], workfiles.ProjectsDir) && strings.EqualFold(segs[2], workfiles.ProjectSkillsDir)
}
