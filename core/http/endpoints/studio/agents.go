package studio

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

// folderOut is the folder of an agent as the API shows it, or nil for an
// agent that works on all the user's files.
func folderOut(st studiosvc.AgentFolderState, ok bool) *schema.ChatsAgentFolder {
	if !ok {
		return nil
	}
	return &schema.ChatsAgentFolder{Path: st.Path, Name: st.Name, Mode: st.Mode, Effective: st.Effective, State: st.State}
}

// foldersIn is the folder choice of a write as a list: folders when sent, else
// the one folder. Nil means the body has none, which keeps the stored folders.
// {"folders": []} is an empty, non-nil list and clears them.
func foldersIn(req schema.ChatsAgentWrite) *[]studiosvc.AgentFolderWrite {
	if req.Folders == nil && req.Folder == nil {
		return nil
	}
	out := []studiosvc.AgentFolderWrite{}
	if req.Folders != nil {
		for _, f := range req.Folders {
			out = append(out, studiosvc.AgentFolderWrite{Path: f.Path, Mode: f.Mode})
		}
	} else if req.Folder.Path != "" {
		out = append(out, studiosvc.AgentFolderWrite{Path: req.Folder.Path, Mode: req.Folder.Mode})
	}
	return &out
}

// folderIn is the folder choice of a write, or nil when the body has none.
func folderIn(f *schema.ChatsAgentFolderWrite) *studiosvc.AgentFolderWrite {
	if f == nil {
		return nil
	}
	return &studiosvc.AgentFolderWrite{Path: f.Path, Mode: f.Mode}
}

// agentFull is agentOut with the folder resolved for the user.
func (h *Handlers) agentFull(c echo.Context, user string, a agents.Agent) schema.ChatsAgent {
	out := agentOut(a)
	out.ServerRunsAtOnce = h.svc.ServerRunsAtOnce()
	h.addFolders(c, &out, user, a, h.svc.AgentFolderRows(c.Request().Context(), user, []agents.Agent{a})[a.ID])
	return out
}

// addFolders puts the folder rows of an agent, and the notice, in its output.
func (h *Handlers) addFolders(c echo.Context, out *schema.ChatsAgent, user string, a agents.Agent, rows []studiosvc.AgentFolderState) {
	if len(rows) == 0 {
		return
	}
	out.Folder = folderOut(rows[0], true)
	for _, r := range rows {
		out.Folders = append(out.Folders, *folderOut(r, true))
	}
	if n := h.svc.SharedNotMounted(c.Request().Context(), user, a); n > 0 {
		out.FolderNotice = &schema.ChatsAgentFolderNotice{NotMounted: n}
	}
}

func agentOut(a agents.Agent) schema.ChatsAgent {
	nz := func(l []string) []string {
		if l == nil {
			return []string{}
		}
		return l
	}
	return schema.ChatsAgent{Paused: a.Paused, ID: a.ID, Owner: a.Principal, Name: a.Name, Description: a.Description, Instructions: a.Instructions, Model: a.Model,
		MCPServers: nz(a.MCPServers), Addons: nz(a.Addons), Collections: nz(a.Collections), Skills: nz(a.Skills), Plugins: nz(a.Plugins),
		Network: networkOf(a.Network), SandboxProfile: a.SandboxProfile, RunsAtOnce: a.RunsAtOnce, Memory: a.Memory, MemorySave: a.MemorySave, ProjectID: a.ProjectID, BuiltinsOff: nz(a.BuiltinsOff), BuiltinsOn: nz(a.BuiltinsOn), Builtins: nz(a.Builtins), Connections: a.Connections, SendTo: sendToOut(a.SendTo), Resources: a.Resources, Created: a.Created, Updated: a.Updated,
		Takes: portsOut(a.Inputs), Gives: portsOut(a.Outputs)}
}

// sendToOut writes the destinations of an agent for the API.
func sendToOut(l []agents.SendTarget) []schema.ChatsSendTarget {
	if len(l) == 0 {
		return nil
	}
	out := make([]schema.ChatsSendTarget, len(l))
	for i, d := range l {
		out[i] = schema.ChatsSendTarget(d)
	}
	return out
}

// sendToIn reads the destinations of an agent; nil stays nil (keep the stored
// ones), an empty list stays empty (clear them).
func sendToIn(l []schema.ChatsSendTarget) []agents.SendTarget {
	if l == nil {
		return nil
	}
	out := make([]agents.SendTarget, len(l))
	for i, d := range l {
		out[i] = agents.SendTarget(d)
	}
	return out
}

// portsOut writes the inputs or outputs of an agent for the API; never nil.
func portsOut(fs []fields.Field) []schema.ChatsAgentPort {
	out := make([]schema.ChatsAgentPort, 0, len(fs))
	for _, f := range fs {
		var sub []schema.ChatsAgentPort
		if len(f.Fields) > 0 {
			sub = portsOut(f.Fields)
		}
		out = append(out, schema.ChatsAgentPort{Path: f.Path, Type: string(f.Type), Items: string(f.Items), Label: f.Label,
			Description: f.Description, Example: f.Example, Fields: sub})
	}
	return out
}

// portsIn reads the inputs or outputs of an agent; nil stays nil (keep the
// stored ones), an empty list stays empty (clear them).
func portsIn(ps []schema.ChatsAgentPort) []fields.Field {
	if ps == nil {
		return nil
	}
	out := make([]fields.Field, 0, len(ps))
	for _, p := range ps {
		var sub []fields.Field
		if len(p.Fields) > 0 {
			sub = portsIn(p.Fields)
		}
		out = append(out, fields.Field{Path: p.Path, Type: fields.Type(p.Type), Items: fields.Type(p.Items), Label: p.Label,
			Description: p.Description, Example: p.Example, Fields: sub})
	}
	return out
}

// agentWriteBody reads an agent write and tells a field the body leaves out
// from an empty one, for the fields where empty means something. The outer
// fields hide the ones of the same name in the embedded struct.
type agentWriteBody struct {
	schema.ChatsAgentWrite
	Network        *string `json:"network"`
	SandboxProfile *string `json:"sandbox_profile"`
}

// agentIn reads the body. A model the user may not use is refused here, so a
// saved agent never names one the service would refuse at the first turn.
// When ok is false the refusal is already written and err is the write result,
// so the caller returns err without writing a second body.
func (h *Handlers) agentIn(c echo.Context) (a agents.Agent, folders *[]studiosvc.AgentFolderWrite, ok bool, err error) {
	var body agentWriteBody
	if err := c.Bind(&body); err != nil {
		return a, nil, false, fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
	}
	req := body.ChatsAgentWrite
	if req.Model != "" && h.models != nil {
		switch err := h.models.Check(c.Request().Context(), auth.GetUser(c), req.Model); {
		case errors.Is(err, ErrUnknownModel):
			return a, nil, false, fail(c, http.StatusBadRequest, "invalid_request_error", "unknown model")
		case errors.Is(err, ErrModelNotAllowed):
			return a, nil, false, fail(c, http.StatusForbidden, "authorization_error", "you may not use this model")
		case err != nil:
			return a, nil, false, failFor(c, err)
		}
	}
	runs := agents.KeepRunsAtOnce
	if req.RunsAtOnce != nil {
		runs = *req.RunsAtOnce
	}
	network, profile := agents.KeepSetting, agents.KeepSetting
	if body.Network != nil {
		network = *body.Network
	}
	if body.SandboxProfile != nil {
		profile = *body.SandboxProfile
	}
	return agents.Agent{Name: req.Name, Description: req.Description, Instructions: req.Instructions, Model: req.Model, RunsAtOnce: runs,
			MCPServers: req.MCPServers, Addons: req.Addons, Collections: req.Collections, Skills: req.Skills, Plugins: req.Plugins, Network: network, SandboxProfile: profile, Memory: req.Memory, MemorySave: req.MemorySave, ProjectID: req.ProjectID,
			BuiltinsOff: req.BuiltinsOff, BuiltinsOn: req.BuiltinsOn, Builtins: req.Builtins, Connections: req.Connections, SendTo: sendToIn(req.SendTo), Resources: req.Resources,
			Inputs: portsIn(req.Takes), Outputs: portsIn(req.Gives)},
		foldersIn(req), true, nil
}

// networkOf is the network preset of an agent as the API shows it: off when
// none was set.
func networkOf(n string) string {
	if n == "" {
		return "off"
	}
	return n
}

// accessOut is the caller's access to an agent as the API shows it.
// A project agent cannot be shared, so Sharing is false for it whatever the
// server can do.
func (h *Handlers) accessOut(acc studiosvc.AgentAccess, a agents.Agent) *schema.ChatsAgentAccess {
	out := &schema.ChatsAgentAccess{Role: acc.Role, Owner: acc.OwnerName, Everyone: acc.Everyone}
	if acc.Owner() {
		n := acc.SharedWith
		out.SharedWith, out.ShareID, out.Sharing = &n, acc.ShareRef, h.svc.AgentSharingAvailable() && a.ProjectID == ""
	}
	return out
}

// sharedOut is an agent shared with the caller. It carries the owner's
// definition only as far as the role allows, and never the owner's
// connections, resources, folders or sharing record: those name things of
// the owner, and the caller runs the agent with their own.
func (h *Handlers) sharedOut(a agents.Agent, acc studiosvc.AgentAccess) schema.ChatsAgent {
	a.Connections, a.SendTo, a.Resources, a.Folders, a.FolderID, a.FolderMode, a.ShareRef, a.ProjectID = nil, nil, nil, nil, 0, "", "", ""
	if acc.Role != studiosvc.AgentRoleView {
		a = agents.Agent{ID: a.ID, Name: a.Name, Description: a.Description, Model: a.Model, Paused: a.Paused, Created: a.Created, Updated: a.Updated}
	}
	out := agentOut(a)
	// The owner's user id stays private: the person it is shared with
	// sees the display name in access.owner only.
	out.Owner = ""
	out.Access = h.accessOut(acc, a)
	return out
}

// agentOwner resolves the owner principal for a saved-agent request, with the
// same rules as projectOwner: an administrator may name another user with
// ?user_id=, anyone else who names another user gets 403.
func (h *Handlers) agentOwner(c echo.Context) (string, bool) {
	return h.projectOwner(c)
}

// ListAgents lists the saved agents.
// @Summary List your saved agents and the agents shared with you.
// @Description Your own agents come first, then the agents other people shared with you. access says which is which: role owner for yours (with sharedWith, the number of grants), use or viewer for a shared one (with owner, the name of the person who shared it). A shared agent carries its full definition only for viewer, and never the owner's connections, resources or folders: you run it with your own.
// @Tags chats
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgentList "Your agents, sorted by name, then the shared ones"
// @Failure 400 {object} schema.ErrorResponse "user_id is not a well-formed user id"
// @Failure 403 {object} schema.ErrorResponse "user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "user not found"
// @Router /api/chats/agents [get]
func (h *Handlers) ListAgents(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	list, err := h.svc.AgentsWithShared(c.Request().Context(), owner)
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsAgentList{Agents: make([]schema.ChatsAgent, 0, len(list))}
	var own []agents.Agent
	for _, e := range list {
		if e.Access.Owner() {
			own = append(own, e.Agent)
		}
	}
	rows := h.svc.AgentFolderRows(c.Request().Context(), owner, own)
	for _, e := range list {
		if !e.Access.Owner() {
			out.Agents = append(out.Agents, h.sharedOut(e.Agent, e.Access))
			continue
		}
		o := agentOut(e.Agent)
		o.ServerRunsAtOnce = h.svc.ServerRunsAtOnce()
		h.addFolders(c, &o, owner, e.Agent, rows[e.Agent.ID])
		o.Access = h.accessOut(e.Access, e.Agent)
		out.Agents = append(out.Agents, o)
	}
	return c.JSON(http.StatusOK, out)
}

// ShareAgent returns the ID of an agent in the sharing API.
// @Summary Get the sharing ID of your agent.
// @Description Makes the agent's record in the sharing API on the first call and returns it on every call. Share the agent with /api/shares/agent/{id}/grants/{principal}, roles use and viewer, or @everyone. Sharing the agent does not share what it uses: share each collection or connection by itself. Only the owner may call it.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgentShareRef "The sharing ID"
// @Failure 400 {object} schema.ErrorResponse "The agent belongs to a project; project agents cannot be shared"
// @Failure 403 {object} schema.ErrorResponse "The agent is shared with you, not yours; or user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such agent"
// @Failure 409 {object} schema.ErrorResponse "Agents cannot be shared on this server"
// @Router /api/chats/agents/{id}/share [post]
func (h *Handlers) ShareAgent(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	ref, err := h.svc.AgentShareRef(c.Request().Context(), owner, c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, schema.ChatsAgentShareRef{Kind: studiosvc.AgentShareKind, ID: ref})
}

// AgentReferences lists what an agent uses.
// @Summary List what your agent uses.
// @Description The add-ons, collections, skills, folders, connections, add-on resources, MCP servers and built-in grants the agent names, with a label each. share says how a reference can be shared with a person you share the agent with; without it the person needs access of their own. Only the owner may call it.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgentReferenceList "The references"
// @Failure 403 {object} schema.ErrorResponse "The agent is shared with you, not yours; or user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such agent"
// @Router /api/chats/agents/{id}/references [get]
func (h *Handlers) AgentReferences(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	refs, err := h.svc.AgentReferences(c.Request().Context(), owner, c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsAgentReferenceList{References: make([]schema.ChatsAgentReference, 0, len(refs))}
	for _, r := range refs {
		o := schema.ChatsAgentReference{Kind: r.Kind, ID: r.ID, Label: r.Label, AddonID: r.AddonID, Mode: r.Mode}
		if r.Share != nil {
			o.Share = &schema.ChatsAgentReferenceShare{Kind: r.Share.Kind, ResourceID: r.Share.ResourceID, Options: r.Share.Options, Roles: r.Share.Roles}
		}
		out.References = append(out.References, o)
	}
	return c.JSON(http.StatusOK, out)
}

// AgentAutomations lists the automations that use an agent.
// @Summary List the automations that use your agent.
// @Description The one-step automations that ask the agent and the workflows with a step of it. A delete of an agent that one of them uses is refused unless force=true. Only the owner may call it.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgentAutomationList "The automations, by name"
// @Failure 403 {object} schema.ErrorResponse "The agent is shared with you, not yours; or user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such agent"
// @Router /api/chats/agents/{id}/automations [get]
func (h *Handlers) AgentAutomations(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	ctx := c.Request().Context()
	if _, err := h.svc.OwnAgent(ctx, owner, c.Param("id")); err != nil {
		return failFor(c, err)
	}
	used, err := h.svc.AgentAutomations(ctx, owner, c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsAgentAutomationList{Automations: make([]schema.ChatsAgentAutomation, 0, len(used))}
	for _, u := range used {
		out.Automations = append(out.Automations, schema.ChatsAgentAutomation{Kind: u.Kind, ID: u.ID, Name: u.Name, TriggerID: u.TriggerID})
	}
	return c.JSON(http.StatusOK, out)
}

// AgentNeeds lists what an agent needs and whether you have it.
// @Summary List what an agent needs and whether you have it.
// @Description For your agent or an agent shared with you: each thing the agent uses, by label, with its state for you. ok: you have it. missing: it is not shared with you (ask the owner, or use your own). unavailable: this server or your account does not offer it. ask: the agent asks for a network (kind network) or a group of built-in tools (kind tool-group) that your chat starts without; you may turn it on in the chat. Nothing else about a thing you cannot see is returned.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgentNeedList "What the agent needs"
// @Failure 404 {object} schema.ErrorResponse "No such agent, or it is not shared with you"
// @Failure 403 {object} schema.ErrorResponse "user_id names another user and you are not an administrator"
// @Router /api/chats/agents/{id}/needs [get]
func (h *Handlers) AgentNeeds(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	needs, err := h.svc.AgentNeeds(c.Request().Context(), owner, c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsAgentNeedList{Needs: make([]schema.ChatsAgentNeed, 0, len(needs))}
	for _, n := range needs {
		out.Needs = append(out.Needs, schema.ChatsAgentNeed{Kind: n.Kind, Label: n.Label, State: n.State})
	}
	return c.JSON(http.StatusOK, out)
}

// CreateAgent saves a new agent.
// @Summary Save an agent.
// @Description An agent is a definition: instructions and exact lists of the MCP servers, add-ons, collections and skills a chat with it may use. A chat gets what the lists name and you may use at that moment, never more. Start a chat with it by passing agent_id to POST /api/chats. folders [{path, mode}] gives the agent up to 8 folders of your files, each read or write (folder {path, mode} is the same with one entry); without them the agent works on all your files.
// @Tags chats
// @Param request body schema.ChatsAgentWrite true "the agent"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 201 {object} schema.ChatsAgent "The saved agent"
// @Failure 400 {object} schema.ErrorResponse "The definition or the folder is not valid"
// @Failure 403 {object} schema.ErrorResponse "user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "user not found"
// @Router /api/chats/agents [post]
func (h *Handlers) CreateAgent(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	a, folders, ok, err := h.agentIn(c)
	if !ok {
		return err
	}
	saved, err := h.svc.SaveAgentWithFolders(c.Request().Context(), owner, a, folders)
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusCreated, h.agentFull(c, owner, saved))
}

// GetAgent reads a saved agent.
// @Summary Read a saved agent of yours or one shared with you.
// @Description An agent shared with you carries its full definition only for the role viewer, and never the owner's connections, resources or folders.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgent "The agent"
// @Failure 400 {object} schema.ErrorResponse "user_id is not a well-formed user id"
// @Failure 403 {object} schema.ErrorResponse "user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such agent, or it is another user's and not shared with you"
// @Router /api/chats/agents/{id} [get]
func (h *Handlers) GetAgent(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	a, acc, err := h.svc.SharedAgent(c.Request().Context(), owner, c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	if !acc.Owner() {
		return c.JSON(http.StatusOK, h.sharedOut(a, acc))
	}
	out := h.agentFull(c, owner, a)
	out.Access = h.accessOut(acc, a)
	return c.JSON(http.StatusOK, out)
}

// UpdateAgent replaces a saved agent.
// @Summary Replace a saved agent.
// @Description The body replaces the agent, but a few fields are kept when it leaves them out, so a client that does not know them cannot change them. Among them: folder and folders (folders [] or folder {path: ""} clears), plugins ([] clears), network ("off" or "" turns it off) and sandbox_profile ("" is the default). Chats that already run with the agent use the new definition from their next turn.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param request body schema.ChatsAgentWrite true "the agent"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgent "The saved agent"
// @Failure 400 {object} schema.ErrorResponse "The definition or the folder is not valid"
// @Failure 403 {object} schema.ErrorResponse "user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/agents/{id} [put]
func (h *Handlers) UpdateAgent(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	a, folders, ok, err := h.agentIn(c)
	if !ok {
		return err
	}
	a.ID = c.Param("id")
	saved, err := h.svc.SaveAgentWithFolders(c.Request().Context(), owner, a, folders)
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, h.agentFull(c, owner, saved))
}

// PauseAgent pauses a saved agent.
// @Summary Pause a saved agent.
// @Description No new run of the agent starts until it is resumed: a chat message, a goal, a trigger, a loop, a sub-agent, an add-on or a messaging app. A run that is going finishes. A run that waits for a free place does not start. An agent that you share is paused for everybody. A refused run has the error type agent_paused (409). Pausing a paused agent changes nothing. Only the owner may call it.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgent "The paused agent"
// @Failure 403 {object} schema.ErrorResponse "The agent is shared with you, not yours; or user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such agent"
// @Router /api/chats/agents/{id}/pause [post]
func (h *Handlers) PauseAgent(c echo.Context) error { return h.setAgentPaused(c, true) }

// ResumeAgent resumes a paused agent.
// @Summary Resume a paused agent.
// @Description Runs of the agent start again. What was refused or skipped while it was paused does not run now: a trigger waits for its next firing. Resuming an agent that is not paused changes nothing. Only the owner may call it.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 200 {object} schema.ChatsAgent "The resumed agent"
// @Failure 403 {object} schema.ErrorResponse "The agent is shared with you, not yours; or user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such agent"
// @Router /api/chats/agents/{id}/resume [post]
func (h *Handlers) ResumeAgent(c echo.Context) error { return h.setAgentPaused(c, false) }

func (h *Handlers) setAgentPaused(c echo.Context, paused bool) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	a, err := h.svc.SetAgentPaused(c.Request().Context(), owner, c.Param("id"), paused)
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, h.agentFull(c, owner, a))
}

// DeleteAgent deletes a saved agent.
// @Summary Delete a saved agent.
// @Description Chats that ran with it keep their history; their next turn runs without the agent's tools. The agent's own memory notes (Memory/agents/{id}) are not part of it: memory says what to do with them. keep (the default) leaves them, listed under Deleted agents on the Memory page until you delete them. delete moves them to the Trash. export answers 200 with a zip file of the notes and then moves them to the Trash (204 when the agent has none). A value that is not one of these is a 400 and nothing is deleted.
// @Tags chats
// @Param id path string true "the agent's id"
// @Param memory query string false "what to do with the agent's own notes" Enums(keep, export, delete) default(keep)
// @Param force query bool false "delete an agent that automations use (GET /api/chats/agents/{id}/automations lists them); they fail their next run"
// @Param user_id query string false "an administrator only: act on behalf of this user id instead of your own"
// @Success 204 "Deleted"
// @Success 200 {file} file "Deleted; a zip file of the agent's notes (memory=export)"
// @Failure 400 {object} schema.ErrorResponse "memory is not keep, export or delete"
// @Failure 403 {object} schema.ErrorResponse "user_id names another user and you are not an administrator"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Failure 409 {object} schema.ErrorResponse "Automations use the agent and force is not true"
// @Router /api/chats/agents/{id} [delete]
func (h *Handlers) DeleteAgent(c echo.Context) error {
	owner, ok := h.agentOwner(c)
	if !ok {
		return nil
	}
	zipped, err := h.svc.DeleteAgentInUse(c.Request().Context(), owner, c.Param("id"), c.QueryParam("memory"), c.QueryParam("force") == "true")
	if err != nil {
		return failFor(c, err)
	}
	if zipped != nil {
		c.Response().Header().Set(echo.HeaderContentDisposition, `attachment; filename="agent-memory-notes.zip"`)
		return c.Blob(http.StatusOK, "application/zip", zipped)
	}
	return c.NoContent(http.StatusNoContent)
}
