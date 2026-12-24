package studio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/contextfiles"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/resourcesets"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// SaveAgent creates a saved agent of the user (a.ID empty) or replaces one (a.ID
// set; it must be the user's). The caller's Principal, Created and Updated are
// ignored. A replace keeps the stored folder and mode: SaveAgentWithFolder
// changes them. It returns the stored agent.
func (s *Service) SaveAgent(ctx context.Context, user string, a agents.Agent) (agents.Agent, error) {
	return s.SaveAgentWithFolder(ctx, user, a, nil)
}

// SaveAgentWithFolder is SaveAgent with a choice of the agent's folder. A nil
// folder keeps the stored folders on a replace, so a caller that does not know
// about folders cannot widen an agent, and takes a.Folders (or the old
// FolderID and FolderMode) as they are on a create. A folder with an empty
// path clears the folders; any other path must be a folder of the user's home
// (see FolderResolver.NodeOf). It sets exactly one folder: SaveAgentWithFolders
// takes a list.
func (s *Service) SaveAgentWithFolder(ctx context.Context, user string, a agents.Agent, folder *AgentFolderWrite) (agents.Agent, error) {
	if folder == nil {
		return s.SaveAgentWithFolders(ctx, user, a, nil)
	}
	list := []AgentFolderWrite{}
	if folder.Path != "" {
		list = append(list, *folder)
	}
	return s.SaveAgentWithFolders(ctx, user, a, &list)
}

// SaveAgentWithFolders is SaveAgent with a choice of the agent's folders. A
// nil list keeps the stored folders on a replace and takes a.Folders as they
// are on a create. An empty list clears them. Otherwise each row is a folder of
// the user's home and its mode; at most agents.MaxFolders rows.
func (s *Service) SaveAgentWithFolders(ctx context.Context, user string, a agents.Agent, folders *[]AgentFolderWrite) (agents.Agent, error) {
	if s.d.Agents == nil {
		return agents.Agent{}, ErrAgentsOff
	}
	p := principal(user)
	keepOff, keepOn, keepGrants := a.BuiltinsOff == nil, a.BuiltinsOn == nil, a.Builtins == nil
	keepConnections := a.Connections == nil
	// The list of destinations too: a client that does not know it cannot
	// widen the agent.
	keepSendTo := a.SendTo == nil
	// A write without Takes or Gives keeps them: an older client must not
	// break the automations that use the agent.
	keepInputs, keepOutputs := a.Inputs == nil, a.Outputs == nil
	// The resources are kept the same way: only a client that sends the field
	// changes what the agent may use.
	keepResources := a.Resources == nil
	// A write without the memory choice keeps the stored one: a client that
	// does not know the field cannot widen what the agent reads or saves.
	keepMemory := a.Memory == ""
	// The save rule of the agent is kept the same way, so an older client
	// cannot drop a stricter rule. A client that knows it writes use_mine to
	// clear it.
	keepMemorySave := a.MemorySave == ""
	if a.MemorySave == agents.MemorySaveUseMine {
		a.MemorySave = ""
	}
	keepProject := a.ProjectID == ""
	// The limit of runs at once is kept the same way: a client that does not
	// send it cannot drop it.
	keepRuns := a.RunsAtOnce == agents.KeepRunsAtOnce
	if keepRuns {
		a.RunsAtOnce = 0
	}
	// Plugins, the network and the sandbox profile likewise: a short write,
	// such as one that only adds a skill, must not reset them.
	keepPlugins := a.Plugins == nil
	keepNetwork, keepProfile := a.Network == agents.KeepSetting, a.SandboxProfile == agents.KeepSetting
	if keepNetwork {
		a.Network = ""
	}
	if keepProfile {
		a.SandboxProfile = ""
	}
	grants, err := cleanGrants(a.Builtins, false)
	if err != nil {
		return agents.Agent{}, fmt.Errorf("%w: %w", agents.ErrInvalid, err)
	}
	a.Builtins = grants
	if folders != nil {
		list, err := s.resolveAgentFolders(ctx, p, *folders)
		if err != nil {
			return agents.Agent{}, err
		}
		a.Folders, a.FolderID, a.FolderMode = list, 0, ""
	}
	if err := agents.Validate(a); err != nil {
		return agents.Agent{}, err
	}
	if err := s.checkRunsAtOnce(a.RunsAtOnce); err != nil {
		return agents.Agent{}, err
	}
	a.Resources = resourcesets.Normalize(a.Resources)
	if err := s.checkReferences(ctx, p, a); err != nil {
		return agents.Agent{}, err
	}
	a.BuiltinsOff, a.BuiltinsOn = s.agentGroups(a.BuiltinsOff, false), s.agentGroups(a.BuiltinsOn, true)
	if folders == nil {
		if err := s.checkSharedRead(ctx, p, a.FolderList()); err != nil {
			return agents.Agent{}, err
		}
	}
	a.Principal, a.Name = p, trimName(a.Name)
	if a.ID == "" && a.ProjectID != "" {
		// A project agent is made in a project of its owner that takes new work.
		if _, err := s.usableProject(ctx, user, a.ProjectID); err != nil {
			if errors.Is(err, session.ErrInvalid) {
				err = fmt.Errorf("%w: %w", agents.ErrInvalid, err)
			}
			return agents.Agent{}, err
		}
	}
	replacing := a.ID != ""
	var stored []agents.SendTarget // the destinations the agent has now
	now := time.Now().UTC()
	a.Updated = now
	if a.ID == "" {
		a.ID, a.Created = newID(), now
	} else {
		old, err := s.d.Agents.Get(ctx, p, a.ID)
		if err != nil {
			return agents.Agent{}, s.ownerOnly(ctx, user, a.ID, err)
		}
		// The project is set at creation: a write may repeat it or leave it
		// out, never change or add one.
		if keepProject {
			a.ProjectID = old.ProjectID
		} else if a.ProjectID != old.ProjectID {
			return agents.Agent{}, fmt.Errorf("%w: the project of an agent cannot be changed", agents.ErrInvalid)
		}
		stored = old.SendTo
		if keepSendTo {
			a.SendTo = old.SendTo
		}
		// Only a move changes the time of the last move.
		a.MovedAt = old.MovedAt
		if folders == nil {
			a.Folders, a.FolderID, a.FolderMode = old.Folders, old.FolderID, old.FolderMode
		}
		// A write that does not mention the tool switches keeps them.
		if keepOff {
			a.BuiltinsOff = old.BuiltinsOff
		}
		if keepOn {
			a.BuiltinsOn = old.BuiltinsOn
		}
		// Likewise for the grants: a client that does not know them cannot
		// widen or narrow the agent.
		if keepInputs {
			a.Inputs = old.Inputs
		}
		if keepOutputs {
			a.Outputs = old.Outputs
		}
		if keepGrants {
			a.Builtins = old.Builtins
		}
		// And for the connections: only the owner who sends the field changes
		// which credential the agent's chats use.
		if keepConnections {
			a.Connections = old.Connections
		}
		if keepResources {
			a.Resources = old.Resources
		}
		if keepMemory {
			a.Memory = old.Memory
		}
		if keepMemorySave {
			a.MemorySave = old.MemorySave
		}
		if keepRuns {
			a.RunsAtOnce = old.RunsAtOnce
		}
		if keepPlugins {
			a.Plugins = old.Plugins
		}
		if keepNetwork {
			a.Network = old.Network
		}
		if keepProfile {
			a.SandboxProfile = old.SandboxProfile
		}
	}
	if err := s.checkSendTo(ctx, p, a.SendTo, stored); err != nil {
		return agents.Agent{}, err
	}
	// A project agent is fenced to its project: the project must take agents
	// now, and the folders it keeps are the project's files and memory folders.
	if a.ProjectID != "" {
		fenced, err := s.checkProjectAgent(ctx, a, folders == nil && replacing)
		if err != nil {
			return agents.Agent{}, projectUnavailableErr(err)
		}
		a = fenced
	}
	// The grant saved_agents is the opt-in group of the same name: the chats of
	// the agent start with it on.
	if slices.Contains(a.Builtins, builtins.GrantSavedAgents) && s.builtins.IsGroup(builtins.GroupSavedAgents) && !slices.Contains(a.BuiltinsOn, builtins.GroupSavedAgents) {
		a.BuiltinsOn = append(slices.Clone(a.BuiltinsOn), builtins.GroupSavedAgents)
	}
	// Likewise the grant history.read and the opt-in group history.
	if slices.Contains(a.Builtins, builtins.GrantHistoryRead) && s.builtins.IsGroup(builtins.GroupHistory) && !slices.Contains(a.BuiltinsOn, builtins.GroupHistory) {
		a.BuiltinsOn = append(slices.Clone(a.BuiltinsOn), builtins.GroupHistory)
	}
	if err := s.d.Agents.Put(ctx, a); err != nil {
		return agents.Agent{}, err
	}
	return s.d.Agents.Get(ctx, p, a.ID)
}

// checkReferences is the part of a save that judges what the agent names: its
// connections and its MCP servers.
func (s *Service) checkReferences(ctx context.Context, p string, a agents.Agent) error {
	if err := s.checkConnections(ctx, p, a.Connections); err != nil {
		return err
	}
	return s.checkMCPServers(ctx, p, a)
}

// ServerRunsAtOnce is the most agent runs the server allows at once, zero when
// it does not limit them.
func (s *Service) ServerRunsAtOnce() int { return s.serverRunsAtOnce() }

// serverRunsAtOnce is the most runs of saved agents that may go at once on
// the server now; zero when the server sets none.
func (s *Service) serverRunsAtOnce() int {
	if s.d.AgentRunsAtOnce == nil {
		return 0
	}
	return max(s.d.AgentRunsAtOnce(), 0)
}

// checkRunsAtOnce refuses a limit of one agent that passes the server's.
func (s *Service) checkRunsAtOnce(n int) error {
	if limit := s.serverRunsAtOnce(); limit > 0 && n > limit {
		return fmt.Errorf("%w: the server allows up to %d agent runs at once; choose %d or fewer, or ask an administrator to raise the limit in Settings", agents.ErrInvalid, limit, limit)
	}
	return nil
}

// CheckImportedAgent runs the definition checks of a save on an agent that
// came from a file, without saving it, so that a caller can refuse before it
// makes anything else (a project) for the import. The folders and the name
// are not judged here: they are chosen and renamed by the import itself.
func (s *Service) CheckImportedAgent(ctx context.Context, user string, a agents.Agent) error {
	if s.d.Agents == nil {
		return ErrAgentsOff
	}
	a.Builtins, _ = cleanGrants(a.Builtins, true)
	if a.MemorySave == agents.MemorySaveUseMine {
		a.MemorySave = ""
	}
	if err := agents.Validate(a); err != nil {
		return err
	}
	return s.checkReferences(ctx, principal(user), a)
}

// Agent returns a saved agent of the user.
func (s *Service) Agent(ctx context.Context, user, id string) (agents.Agent, error) {
	if s.d.Agents == nil {
		return agents.Agent{}, ErrAgentsOff
	}
	return s.d.Agents.Get(ctx, principal(user), id)
}

// Agents lists the saved agents of the user, sorted by name.
func (s *Service) Agents(ctx context.Context, user string) ([]agents.Agent, error) {
	if s.d.Agents == nil {
		return nil, ErrAgentsOff
	}
	return s.d.Agents.List(ctx, principal(user))
}

// DeleteAgent removes a saved agent. Chats that ran with it keep their record;
// their next turn runs without tools and says the agent was deleted.
func (s *Service) DeleteAgent(ctx context.Context, user, id string) error {
	if s.d.Agents == nil {
		return ErrAgentsOff
	}
	ag, err := s.d.Agents.Get(ctx, principal(user), id)
	if err != nil {
		return s.ownerOnly(ctx, user, id, err)
	}
	if err := s.d.Agents.Delete(ctx, principal(user), id); err != nil {
		return err
	}
	s.forgetAgentShares(ctx, principal(user), ag)
	return nil
}

// OwnAgent returns a saved agent of the user for an action that is the
// owner's alone, such as an export. An agent that is only shared with the
// user is ErrAgentNotOwner.
func (s *Service) OwnAgent(ctx context.Context, user, id string) (agents.Agent, error) {
	return s.ownAgent(ctx, user, id)
}

// What happens to the notes of an agent that is deleted.
const (
	// AgentNotesKeep leaves the notes where they are. They show on the Memory
	// page under Deleted agents until the person deletes them. The default.
	AgentNotesKeep = "keep"
	// AgentNotesExport returns the notes as a zip file and then moves them to
	// the Trash.
	AgentNotesExport = "export"
	// AgentNotesDelete moves the notes to the Trash.
	AgentNotesDelete = "delete"
)

// ValidAgentNotes reports whether v says what to do with the notes of a
// deleted agent. Empty is keep.
func ValidAgentNotes(v string) bool {
	switch v {
	case "", AgentNotesKeep, AgentNotesExport, AgentNotesDelete:
		return true
	}
	return false
}

// DeleteAgentWithNotes removes a saved agent and does with its own notes
// (Memory/agents/<id>/) what notes says: keep, export or delete. For export it
// returns the zip of the notes, built before anything is removed, so a failure
// leaves the agent and its notes as they were; the zip is nil when the agent
// has no notes. The notes go to the Trash, as the Memory page does, so a
// mistake can be undone from the Files page. The agent is deleted first; when
// the notes then cannot be moved they stay, listed under Deleted agents, and
// the error says so.
func (s *Service) DeleteAgentWithNotes(ctx context.Context, user, id, notes string) ([]byte, error) {
	if !ValidAgentNotes(notes) {
		return nil, fmt.Errorf("%w: memory must be keep, export or delete", ErrInvalidSettings)
	}
	if s.d.Agents == nil {
		return nil, ErrAgentsOff
	}
	ag, err := s.d.Agents.Get(ctx, principal(user), id)
	if err != nil {
		return nil, s.ownerOnly(ctx, user, id, err)
	}
	var zipped []byte
	if notes == AgentNotesExport {
		var buf bytes.Buffer
		switch _, err := s.ExportMemory(ctx, user, &buf, string(contextfiles.ScopeAgent), id); {
		case errors.Is(err, ErrNoNotes):
		case err != nil:
			return nil, err
		default:
			zipped = buf.Bytes()
		}
	}
	if err := s.d.Agents.Delete(ctx, principal(user), id); err != nil {
		return nil, err
	}
	s.forgetAgentShares(ctx, principal(user), ag)
	if notes == AgentNotesExport || notes == AgentNotesDelete {
		if err := s.d.Files.DeleteHome(ctx, principal(user), "Memory/agents/"+id); err != nil {
			return zipped, fmt.Errorf("%w: %v", ErrAgentNotesKept, err)
		}
	}
	return zipped, nil
}

// ErrAgentNotesKept means the agent was deleted but its notes could not be
// moved to the Trash. They stay, under Deleted agents on the Memory page.
var ErrAgentNotesKept = errors.New("studio: the agent was deleted, but its notes could not be removed")

func trimName(n string) string { return strings.TrimSpace(n) }

// ErrNoTemplate means no starter agent has this ID.
var ErrNoTemplate = errors.New("studio: no such agent template")

// ImportAgent saves an agent that came from a file as a new agent of the user.
// When the user already has an agent with the name, " (2)", " (3)" and so on
// is added to the name. The ID, owner and times of the file are not used.
//
// folder is the folder the file names, or nil for a file without one. Its
// path is looked up in the importing user's home. When there is no such
// folder (or the path is empty), the agent keeps the mode and gets no folder,
// the unset state: it does not start until the user chooses one. It is never
// saved as an agent without a folder.
func (s *Service) ImportAgent(ctx context.Context, user string, a agents.Agent, folder *AgentFolderWrite) (agents.Agent, error) {
	if folder == nil {
		return s.ImportAgentFolders(ctx, user, a, nil)
	}
	return s.ImportAgentFolders(ctx, user, a, []AgentFolderWrite{*folder})
}

// ImportAgentFolders is ImportAgent for a file that lists several folders. A
// folder that is not found in the importing user's files stays in the list as
// a row that is not chosen, so the person can see which one to fix.
//
// For a project agent (a.ProjectID set by the caller from the request, never
// from the file) the folders are the project-relative entries of the file:
// see ProjectImportFilesMode. The agent gets the project's own two folders.
func (s *Service) ImportAgentFolders(ctx context.Context, user string, a agents.Agent, folders []AgentFolderWrite) (agents.Agent, error) {
	a.ID, a.FolderID, a.FolderMode, a.Folders = "", 0, "", nil
	// A file from a server that has more grants still imports; the grants
	// this server does not declare are dropped.
	a.Builtins, _ = cleanGrants(a.Builtins, true)
	if a.ProjectID != "" {
		return s.importProjectAgent(ctx, user, a, folders)
	}
	if len(folders) > agents.MaxFolders {
		return agents.Agent{}, folderRefused("an agent may have at most %d folders", agents.MaxFolders)
	}
	p := principal(user)
	var list []agents.AgentFolder
	for _, folder := range folders {
		if folder.Mode != agents.FolderRead && folder.Mode != agents.FolderWrite {
			return agents.Agent{}, folderRefused("the mode must be read or write")
		}
		row := agents.AgentFolder{Mode: folder.Mode}
		if folder.Path != "" {
			id, _, err := s.resolveAgentFolder(ctx, p, folder)
			switch {
			case err == nil:
				row.Node = id
			case errors.Is(err, ErrAgentFolder), errors.Is(err, files.ErrUnavailable):
				// Unset: the user chooses the folder here.
			default:
				return agents.Agent{}, err
			}
		}
		// The same folder twice, or a shared folder with write, is not
		// carried over: the row is left unset.
		for _, o := range list {
			if row.Node != 0 && o.Node == row.Node {
				row.Node = 0
			}
		}
		list = append(list, row)
	}
	if err := s.checkSharedRead(ctx, p, list); err != nil {
		for i := range list {
			if list[i].Mode == agents.FolderWrite && list[i].Node > 0 {
				if path, ok := s.FolderResolver().PathOf(ctx, p, list[i].Node); ok && isSharedPath(path) {
					list[i].Mode = agents.FolderRead
				}
			}
		}
	}
	a.Folders = list
	return s.saveRenamed(ctx, user, a)
}

// importProjectAgent saves an imported agent as a project agent. The project
// must be one of the user's own that takes new work; the folders are the
// project's files and memory folders, the files one at the mode the file
// chose. The save goes through SaveAgent, so every rule of a project agent
// applies.
func (s *Service) importProjectAgent(ctx context.Context, user string, a agents.Agent, folders []AgentFolderWrite) (agents.Agent, error) {
	a.Principal = principal(user)
	if _, err := s.usableProject(ctx, user, a.ProjectID); err != nil {
		if errors.Is(err, session.ErrInvalid) {
			err = fmt.Errorf("%w: %w", agents.ErrInvalid, err)
		}
		return agents.Agent{}, err
	}
	f, err := s.fenceOfAgent(ctx, a)
	if err != nil {
		return agents.Agent{}, projectUnavailableErr(err)
	}
	mode, _, err := ProjectImportFilesMode(folders)
	if err != nil {
		return agents.Agent{}, err
	}
	a.Folders = projectFolders(f, mode)
	return s.saveRenamed(ctx, user, a)
}

// saveRenamed saves an imported agent as a new one: a name the user already
// has gets " (2)", " (3)" and so on, up to maxImportRenames names.
func (s *Service) saveRenamed(ctx context.Context, user string, a agents.Agent) (agents.Agent, error) {
	name := trimName(a.Name)
	for n := 1; n <= maxImportRenames; n++ {
		a.Name = name
		if n > 1 {
			a.Name = fmt.Sprintf("%s (%d)", name, n)
		}
		saved, err := s.SaveAgent(ctx, user, a)
		if !errors.Is(err, agents.ErrNameTaken) {
			return saved, err
		}
	}
	return agents.Agent{}, agents.ErrNameTaken
}

// ProjectImportFilesMode reads the folder entries of an agent file for an
// import into a project. The entries are project-relative: files (or a path
// below it) chooses the files mode; memory is always read and needs no entry.
// A file without folder entries gets the files mode write, the default of a
// project agent. Otherwise the files mode is write only when a files entry
// says write and none says read: an entry that is only memory, or that says
// read, gives read, so a file never widens access. An entry that is neither
// files nor memory (such as a path of the exporter's files) is ignored, and
// the warnings say how many. A mode that is not read or write is refused, as
// for any other folder.
func ProjectImportFilesMode(folders []AgentFolderWrite) (mode string, warnings []string, err error) {
	write, read, ignored := false, false, 0
	for _, f := range folders {
		if f.Mode != agents.FolderRead && f.Mode != agents.FolderWrite {
			return "", nil, folderRefused("the mode must be read or write")
		}
		rel := strings.Trim(f.Path, "/")
		switch {
		case rel == "files" || strings.HasPrefix(rel, "files/"):
			write, read = write || f.Mode == agents.FolderWrite, read || f.Mode == agents.FolderRead
		case rel == "memory" || strings.HasPrefix(rel, "memory/"):
		default:
			ignored++
		}
	}
	if ignored > 0 {
		warnings = append(warnings, fmt.Sprintf("%d folder entries of the file are not folders of the project and were ignored. The agent works in the files and memory of its project.", ignored))
	}
	if len(folders) == 0 || (write && !read) {
		return agents.FolderWrite, warnings, nil
	}
	return agents.FolderRead, warnings, nil
}

// maxImportRenames is how many names an import tries before it gives up.
const maxImportRenames = 20

// CreateAgentFromTemplate saves a starter agent as an agent of the user. A
// non-empty name replaces the template's.
func (s *Service) CreateAgentFromTemplate(ctx context.Context, user, id, name string) (agents.Agent, error) {
	t, ok := agents.TemplateByID(id)
	if !ok {
		return agents.Agent{}, ErrNoTemplate
	}
	if strings.TrimSpace(name) == "" {
		name = t.Name
	}
	// A new agent starts with the default choice of notes: it reads yours and
	// its own, and saves to its own.
	return s.SaveAgent(ctx, user, agents.Agent{Name: name, Description: t.Description, Instructions: t.Instructions, Memory: agents.MemoryMineAndOwn})
}

// AgentRun is a chat that ran with a saved agent: one the person had with it,
// one a trigger started, or one a connector started.
type AgentRun struct {
	Chat session.ChatRecord
	Turn store.TurnInfo
}

// AgentHistory is the runs of a saved agent, newest first, with the counts of
// all of them.
type AgentHistory struct {
	Runs                   []AgentRun
	Total, Failed, Running int
}

// maxHistoryScan is how many of the user's newest chats are searched for the
// runs of an agent.
const maxHistoryScan = 5000

// AgentRuns returns the chats of the user that ran with the agent, newest
// first, up to limit, and counts all that are in the newest maxHistoryScan.
// For an agent shared with the user these are the user's own chats with it.
func (s *Service) AgentRuns(ctx context.Context, user, id string, limit int) (AgentHistory, error) {
	if _, _, err := s.SharedAgent(ctx, user, id); err != nil {
		return AgentHistory{}, err
	}
	p := principal(user)
	var (
		h      AgentHistory
		cursor session.ChatCursor
		seen   int
	)
	for seen < maxHistoryScan {
		page, err := s.d.Store.ListChats(ctx, p, cursor, 200)
		if err != nil {
			return AgentHistory{}, err
		}
		for _, rec := range page {
			if rec.AgentID != id || rec.Kind == session.KindSubAgent {
				continue
			}
			info, err := s.d.Store.Turn(ctx, p, rec.ID)
			if err != nil {
				continue // deleted meanwhile
			}
			h.Total++
			switch {
			case info.Running:
				h.Running++
			case info.Last == store.TurnFailed || info.Last == store.TurnInterrupted:
				h.Failed++
			}
			if limit <= 0 || len(h.Runs) < limit {
				h.Runs = append(h.Runs, AgentRun{Chat: rec, Turn: info})
			}
		}
		seen += len(page)
		if len(page) < 200 {
			break
		}
		last := page[len(page)-1]
		cursor = session.ChatCursor{Updated: last.Updated, ID: last.ID}
	}
	return h, nil
}

// agentGroups keeps the switch groups of an agent that this server has, with
// the opt-in ones in on and the others in off. A group this server does not
// offer is dropped, not refused: an agent file from a server with more tools
// (files or collections on) must still import. A chat of the agent has the
// groups the server offers.
func (s *Service) agentGroups(groups []string, optIn bool) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		if !seen[g] && s.builtins.IsGroup(g) && s.builtins.IsOptIn(g) == optIn {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}
