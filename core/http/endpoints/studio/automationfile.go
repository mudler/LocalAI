package studio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Export and import of automations. A file holds what the automation does and
// nothing that belongs to the account that wrote it: no secret, sample, run,
// permission, delivery channel, project, approver or connection. The same
// stripping runs on import, since a file can be written by hand.

// maxAutomationFile bounds the body of an import.
const maxAutomationFile = 256 << 10

// stepKinds knows what each kind of step keeps out of a file.
var stepKinds = nodes.Registry()

// secretArg matches the names of add-on arguments that are likely to hold a
// credential. Their values never leave in a file.
var secretArg = regexp.MustCompile(`(?i)(secret|token|passw|api[_-]?key|private[_-]?key|authorization|cookie|credential)`)

// automationParts is what the account knows, for turning ids into names.
type automationParts struct {
	agentNames map[string]string // id -> name
	agentIDs   map[string]string // name -> id
	addons     map[string]bool
	// connections are the ids of the person's connections.
	connections map[string]bool
	events      map[string]contract.EventDeclaration // add-on "\x00" type
}

func (h *Handlers) automationParts(ctx context.Context, host *studiosvc.Triggers, user string) (automationParts, error) {
	p := automationParts{agentNames: map[string]string{}, agentIDs: map[string]string{}, addons: map[string]bool{},
		connections: map[string]bool{}, events: map[string]contract.EventDeclaration{}}
	cat, err := host.AutomationCatalog(ctx, user)
	if err != nil {
		return p, err
	}
	for _, a := range cat.Agents {
		p.agentNames[a.ID] = a.Name
		if _, taken := p.agentIDs[a.Name]; !taken {
			p.agentIDs[a.Name] = a.ID
		}
	}
	for _, s := range cat.Sources {
		p.addons[s.ID] = true
		for _, d := range s.Events {
			p.events[s.ID+"\x00"+d.Type] = d
		}
	}
	if c := h.svc.Connectors(); c != nil {
		list, err := c.ListConnectors(ctx, user)
		if err != nil {
			return p, err
		}
		for _, b := range list {
			p.connections[b.ID] = true
		}
	}
	return p, nil
}

// portableSetup keeps the choices of a start that mean the same on another
// account: a connection does not. Without the declaration nothing is kept,
// since a value cannot be told from a connection.
func (p automationParts) portableSetup(source, eventType string, setup map[string]string) map[string]string {
	d, ok := p.events[source+"\x00"+eventType]
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, s := range d.Setup {
		if v := setup[s.Name]; v != "" && s.Type != contract.SetupConnection && !p.connections[v] {
			out[s.Name] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// scrub removes credentials and connection ids from the fixed arguments of an
// add-on call.
func (p automationParts) scrub(v any) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if secretArg.MatchString(k) {
				continue
			}
			if kept, ok := p.scrub(val); ok {
				out[k] = kept
			}
		}
		return out, true
	case []any:
		out := []any{}
		for _, val := range x {
			if kept, ok := p.scrub(val); ok {
				out = append(out, kept)
			}
		}
		return out, true
	case string:
		return x, !p.connections[x]
	}
	return v, true
}

// stripStep removes from a step what belongs to one account. Each kind knows
// what that is in its config. agentRef maps the agent of a step: to its name
// for a file, to an id for an import. needAddon hears of each add-on a step
// needs.
func (p automationParts) stripStep(st *schema.ChatsWorkflowStep, agentRef func(string) string, needAddon func(string)) {
	st.Approval = ""
	if st.Ask != nil {
		ask := *st.Ask
		ask.Who = nil
		st.Ask = &ask
	}
	var cfg map[string]any
	if json.Unmarshal(st.Config, &cfg) != nil || cfg == nil {
		return
	}
	if k, ok := stepKinds.Kind(st.Kind); ok {
		k.Port(cfg, node.Porting{Agent: agentRef, NeedAddon: needAddon, Scrub: func(v any) any {
			out, _ := p.scrub(v)
			return out
		}})
	}
	if raw, err := json.Marshal(cfg); err == nil {
		st.Config = raw
	}
}

// fileStart is the trigger of an automation as a file holds it.
func (p automationParts) fileStart(ctx context.Context, host *studiosvc.Triggers, t triggers.Trigger) schema.ChatsTriggerWrite {
	v := triggerOut(ctx, host, t, false)
	return schema.ChatsTriggerWrite{Name: v.Name, Prompt: v.Prompt, Kind: v.Kind, Schedule: v.Schedule, TimeZone: v.TimeZone, Folder: v.Folder,
		QuietSeconds: v.QuietSeconds, Source: v.Source, EventType: v.EventType, Matches: v.Matches, DailyCap: t.DailyCap, RunLimit: v.RunLimit,
		AgentID: p.agentNames[t.AgentID], Model: v.Model, MinGapSeconds: v.MinGapSeconds, Plan: &v.Plan, Watch: v.Watch,
		Conditions: v.Conditions, Fields: v.Fields, Setup: p.portableSetup(t.Source, t.EventType, t.Setup)}
}

// automationFile builds the file of a trigger, a workflow, or both.
func (h *Handlers) automationFile(ctx context.Context, host *studiosvc.Triggers, user string, t *triggers.Trigger, wf *workflows.Workflow) (schema.ChatsAutomationFile, error) {
	out := schema.ChatsAutomationFile{Format: schema.ChatsAutomationFileFormat}
	p, err := h.automationParts(ctx, host, user)
	if err != nil {
		return out, err
	}
	agents, addons := map[string]bool{}, map[string]bool{}
	ref := func(id string) string {
		name := p.agentNames[id]
		if name != "" {
			agents[name] = true
		}
		return name
	}
	if t != nil {
		start := p.fileStart(ctx, host, *t)
		ref(t.AgentID)
		if t.Kind == triggers.KindEvent && p.addons[t.Source] {
			addons[t.Source] = true
		}
		out.Name, out.Start = t.Name, &start
	}
	if wf != nil {
		v := workflowOut(*wf, nil)
		keep := v.KeepDetailsSeconds
		body := schema.ChatsWorkflowWrite{Name: v.Name, Description: v.Description, Steps: v.Steps, Links: v.Links, Limits: v.Limits, KeepDetailsSeconds: &keep}
		for i := range body.Steps {
			p.stripStep(&body.Steps[i], ref, func(id string) { addons[id] = true })
		}
		out.Name, out.Workflow = wf.Name, &body
	}
	out.Needs = schema.ChatsAutomationFileNeeds{Agents: sortedKeys(agents), Addons: sortedKeys(addons)}
	return out, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sendAutomationFile(c echo.Context, f schema.ChatsAutomationFile) error {
	name := strings.Trim(regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(f.Name, "-"), "-")
	if name == "" {
		name = "automation"
	}
	c.Response().Header().Set("Content-Disposition", `attachment; filename="`+strings.ToLower(name)+`.json"`)
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, f)
}

// ExportTrigger gives an automation as a file, by its trigger.
// @Summary Export an automation by its trigger.
// @Description The format is localai.automation/1: the start, and the steps when the trigger starts a workflow. It holds no secret, sample, run, permission, delivery channel, approver or connection; agents are named. Your instructions and fixed values are in it, so read it before you share it.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 200 {object} schema.ChatsAutomationFile "The file"
// @Failure 404 {object} schema.ErrorResponse "No such trigger"
// @Router /api/chats/triggers/{id}/export [get]
func (h *Handlers) ExportTrigger(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	ctx, user := c.Request().Context(), userID(c)
	t, err := host.GetTrigger(ctx, user, c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	var wf *workflows.Workflow
	if w := h.svc.Workflows(); w != nil {
		found, has, err := w.WorkflowOfTrigger(ctx, user, t.ID)
		if err != nil {
			return failWorkflow(c, err)
		}
		if has {
			wf = &found
		}
	}
	f, err := h.automationFile(ctx, host, user, &t, wf)
	if err != nil {
		return failTrigger(c, err)
	}
	return sendAutomationFile(c, f)
}

// ExportWorkflow gives a workflow as a file.
// @Summary Export a workflow.
// @Description The same localai.automation/1 file as the export of a trigger, with the start of the workflow when it has one.
// @Tags chats
// @Param id path string true "workflow id"
// @Success 200 {object} schema.ChatsAutomationFile "The file"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id}/export [get]
func (h *Handlers) ExportWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	ctx, user := c.Request().Context(), userID(c)
	wf, _, err := w.GetWorkflow(ctx, user, c.Param("id"))
	if err != nil {
		return failWorkflow(c, err)
	}
	var t *triggers.Trigger
	if wf.Start.TriggerID != "" {
		found, err := host.GetTrigger(ctx, user, wf.Start.TriggerID)
		if err != nil && !errors.Is(err, triggers.ErrNotFound) {
			return failTrigger(c, err)
		}
		if err == nil {
			t = &found
		}
	}
	f, err := h.automationFile(ctx, host, user, t, &wf)
	if err != nil {
		return failTrigger(c, err)
	}
	return sendAutomationFile(c, f)
}

// ImportAutomation makes an automation from a file.
// @Summary Import an automation.
// @Description Makes the trigger and, when the file has steps, the workflow of an exported localai.automation/1 file, turned off. Permissions, delivery channels, connections and approvers are never taken from the file; a webhook gets a new address and secret (rotate it to see one). Agents are matched by name. setup gives the choices a watched add-on event needs on this server. At most 256 KiB.
// @Tags chats
// @Param request body schema.ChatsAutomationImport true "the file"
// @Success 201 {object} schema.ChatsAutomationImported "What was made"
// @Failure 400 {object} schema.ErrorResponse "Not an automation file, or this server refuses it"
// @Router /api/chats/automations/import [post]
func (h *Handlers) ImportAutomation(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsAutomationImport
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, maxAutomationFile)
	if err := json.NewDecoder(c.Request().Body).Decode(&req); err != nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "the body is not a JSON automation file of at most 256 KiB")
	}
	f := req.File
	if f.Format != schema.ChatsAutomationFileFormat || (f.Start == nil && f.Workflow == nil) {
		return fail(c, http.StatusBadRequest, typeInvalid, "not a "+schema.ChatsAutomationFileFormat+" file")
	}
	var wfs *studiosvc.Workflows
	if f.Workflow != nil {
		if wfs, ok = h.workflowsHost(c); !ok {
			return nil
		}
	}
	ctx, user := c.Request().Context(), userID(c)
	p, err := h.automationParts(ctx, host, user)
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsAutomationImported{MissingAgents: []string{}, MissingAddons: []string{}, Problems: []schema.ChatsWorkflowProblem{}}
	missing := map[string]bool{}
	ref := func(name string) string {
		id := p.agentIDs[name]
		if id == "" && name != "" {
			missing[name] = true
		}
		return id
	}
	for _, a := range f.Needs.Addons {
		if !p.addons[a] {
			out.MissingAddons = append(out.MissingAddons, a)
		}
	}

	var made *triggers.Trigger
	if s := f.Start; s != nil {
		in := *s
		in.AgentID = ref(s.AgentID)
		in.Enabled, in.Secret, in.Acts, in.Delivery, in.SourceChatID = false, "", nil, nil, ""
		in.Setup = p.portableSetup(in.Source, in.EventType, in.Setup)
		for name, v := range req.Setup {
			if in.Setup == nil {
				in.Setup = map[string]string{}
			}
			in.Setup[name] = v
		}
		input, err := triggerIn(in)
		if err != nil {
			return failTrigger(c, err)
		}
		t, err := host.CreateTrigger(ctx, user, input)
		if err != nil {
			return failTrigger(c, err)
		}
		made, out.TriggerID = &t, t.ID
	}
	if f.Workflow != nil {
		body := *f.Workflow
		body.Version, body.ProjectID, body.Acts, body.TriggerID = 0, "", nil, out.TriggerID
		body.Steps = slices.Clone(body.Steps)
		for i := range body.Steps {
			p.stripStep(&body.Steps[i], ref, func(string) {})
		}
		saved, problems, err := wfs.SaveWorkflow(ctx, user, workflowIn(body), 0)
		if err != nil {
			// Half an automation would run as a chat of its own: take it back.
			if made != nil {
				if derr := host.DeleteTrigger(context.WithoutCancel(ctx), user, made.ID); derr != nil {
					return failTrigger(c, errors.Join(err, derr))
				}
			}
			return failWorkflow(c, err)
		}
		out.WorkflowID, out.Problems = saved.ID, problemsOut(problems)
	}
	out.MissingAgents = sortedKeys(missing)
	return c.JSON(http.StatusCreated, out)
}

// AdminListWorkflows lists the workflows of every user.
// @Summary List the workflows of every user (administrators).
// @Description Owner, name, state and the kinds of the steps. No instructions, arguments or received data.
// @Tags chats
// @Success 200 {object} schema.ChatsAdminWorkflowList "Every user's workflows, by owner and name"
// @Failure 403 {object} schema.ErrorResponse "Not an administrator"
// @Router /api/chats/admin/workflows [get]
func (h *Handlers) AdminListWorkflows(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	list, err := w.AdminWorkflows(c.Request().Context())
	if err != nil {
		return failWorkflow(c, err)
	}
	out := schema.ChatsAdminWorkflowList{Workflows: make([]schema.ChatsAdminWorkflow, 0, len(list))}
	for _, wf := range list {
		out.Workflows = append(out.Workflows, adminWorkflowOut(wf))
	}
	return c.JSON(http.StatusOK, out)
}

func adminWorkflowOut(wf workflows.Workflow) schema.ChatsAdminWorkflow {
	kinds := make([]string, len(wf.Steps))
	for i, s := range wf.Steps {
		kinds[i] = s.Kind
	}
	return schema.ChatsAdminWorkflow{ID: wf.ID, Owner: wf.Owner, Name: wf.Name, Enabled: wf.Enabled, TriggerID: wf.Start.TriggerID, Steps: kinds, Updated: wf.Updated.UTC()}
}

// AdminWorkflowRuns lists the runs of a workflow of any user.
// @Summary List the runs of a workflow of any user (administrators).
// @Description Status and times only: no received data and no error text.
// @Tags chats
// @Param id path string true "workflow id"
// @Param limit query int false "How many runs, newest first (default 20, at most 200)"
// @Success 200 {object} schema.ChatsWorkflowRunList "The runs, newest first"
// @Failure 404 {object} schema.ErrorResponse "No such workflow"
// @Router /api/chats/admin/workflows/{id}/runs [get]
func (h *Handlers) AdminWorkflowRuns(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	runs, err := w.AdminWorkflowRuns(c.Request().Context(), c.Param("id"), intParam(c, "limit", 20, 200))
	if err != nil {
		return failWorkflow(c, err)
	}
	out := schema.ChatsWorkflowRunList{Runs: make([]schema.ChatsWorkflowRun, 0, len(runs))}
	for _, r := range runs {
		v := workflowRunOut(r)
		v.Input, v.Error = nil, ""
		out.Runs = append(out.Runs, v)
	}
	return c.JSON(http.StatusOK, out)
}

// AdminDisableWorkflow switches a workflow of any user off.
// @Summary Switch off a workflow of any user (administrators).
// @Tags chats
// @Param id path string true "workflow id"
// @Success 200 {object} schema.ChatsAdminWorkflow "The workflow, now off"
// @Failure 404 {object} schema.ErrorResponse "No such workflow"
// @Router /api/chats/admin/workflows/{id}/disable [post]
func (h *Handlers) AdminDisableWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	wf, err := w.AdminDisableWorkflow(c.Request().Context(), c.Param("id"))
	if err != nil {
		return failWorkflow(c, err)
	}
	return c.JSON(http.StatusOK, adminWorkflowOut(wf))
}

// AdminDeleteWorkflow deletes a workflow of any user.
// @Summary Delete a workflow of any user with its runs and its start (administrators).
// @Tags chats
// @Param id path string true "workflow id"
// @Success 204 "Deleted"
// @Failure 404 {object} schema.ErrorResponse "No such workflow"
// @Router /api/chats/admin/workflows/{id} [delete]
func (h *Handlers) AdminDeleteWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	if err := w.AdminDeleteWorkflow(c.Request().Context(), c.Param("id")); err != nil {
		return failWorkflow(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
