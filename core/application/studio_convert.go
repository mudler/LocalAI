package application

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/convert"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/skills"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
)

// studioConversionLink is where a notification of a conversion leads.
const studioConversionLink = "/app/chats/conversion"

// StudioConversion returns the report of the last conversion, and whether there
// is one. It holds the items of every user: the caller filters.
func (a *Application) StudioConversion(ctx context.Context) (convert.Report, bool, error) {
	if a.studioMarks == nil {
		return convert.Report{}, false, nil
	}
	return a.studioMarks.Report(ctx)
}

// prepareStudioConversion opens the marks, so the report can be read from the
// start on. It does not convert: see ConvertStudioData.
func (a *Application) prepareStudioConversion(svc *studio.Service) {
	marks, err := a.studioConversionMarks()
	if err != nil {
		xlog.Warn("Chats: the old data is not converted: no place for the marks", "error", err)
		return
	}
	a.studioMarks = marks
	svc.SetConversion(marks)
	// Without the collections service nothing starts later that the conversion
	// waits for, so it starts now. It runs on its own: a long history, or in a
	// cluster the lock another frontend holds, must not delay the server.
	if !a.applicationConfig.Collections.Enabled {
		go runStudioConversion(a)
	}
}

// runStudioConversion converts the old data. A test replaces it.
var runStudioConversion = func(a *Application) { a.ConvertStudioData() }

// ConvertStudioData turns what the old chat, agents, tasks and skills left into
// definitions of the chats. What was converted is marked, so a later run does
// nothing for it. In a cluster one frontend converts at a time, and the others
// find the marks when their turn comes.
//
// It runs after the collections service has started (the server calls it right
// after StartCollections, off the start-up path, as the import of a long history
// takes time): an agent with a knowledge base gets the grant on the collection
// named like it only when the service can list the collections. When the
// service is off the conversion runs at once, and such an agent is reported as
// failed, not converted without its grant.
func (a *Application) ConvertStudioData() {
	svc := a.studioService
	if svc == nil || a.studioMarks == nil {
		return
	}
	a.studioConvertMu.Lock()
	defer a.studioConvertMu.Unlock()
	ctx := a.backgroundContext()
	zone, note := convert.LocalZone()
	// The previous release kept the pool, the skills and the connectors in the
	// state directory, else in the data path, else in the configuration folder.
	stateDir := cmp.Or(a.applicationConfig.Collections.StateDir, a.applicationConfig.DataPath, a.applicationConfig.DynamicConfigsDir)
	src := convert.Sources{StateDir: stateDir, DataDir: a.applicationConfig.DataPath,
		DB: a.authDB, AuthEnabled: a.authDB != nil, Zone: zone, ZoneNote: note}
	if owner, err := auth.LegacyOwnerID(a.authDB, a.applicationConfig.Auth.LegacyOwnerEmail); err != nil {
		xlog.Warn("chats conversion: legacy owner lookup failed, root items stay unconverted", "error", err)
	} else {
		src.RootOwner = owner
	}
	run := func() error {
		rep, err := convert.Run(ctx, src, studioTargets{a: a, svc: svc}, a.studioMarks)
		if err != nil {
			return err
		}
		if n := rep.Unowned(); n > 0 {
			xlog.Warn(unownedWarning, "what", "agents, skills, triggers and chats", "items", n)
		}
		a.tellConversion(ctx, rep)
		return nil
	}
	var err error
	if a.Distributed() != nil && a.authDB != nil {
		err = advisorylock.WithLockCtx(ctx, a.authDB, advisorylock.KeyChatsConvert, run)
	} else {
		err = run()
	}
	if err != nil {
		xlog.Warn("Chats: the old data could not be converted", "error", err)
	}
}

// unownedWarning is the start-up line for data made while auth was off that no
// account can see: the root storage area of a server with accounts and no
// legacy owner (#12665).
const unownedWarning = "Authentication is on and data made while it was off has no owner, so no account can see it. " +
	"Set LOCALAI_AUTH_LEGACY_OWNER to the email of the account that should keep it, then restart"

// warnUnownedCollections logs unownedWarning when the root area of the
// collections holds collections that no account can reach. It returns how
// many it found.
func (a *Application) warnUnownedCollections() int {
	svc := a.CollectionsService()
	if svc == nil || a.authDB == nil || a.applicationConfig.Auth.LegacyOwnerEmail != "" {
		return 0
	}
	cols, err := svc.ListForUser("")
	if err != nil || len(cols) == 0 {
		return 0
	}
	xlog.Warn(unownedWarning, "what", "collections", "items", len(cols))
	return len(cols)
}

// studioConversionMarks keeps the marks beside the chats: in the auth database,
// in a folder under the data path, or nowhere (then nothing is converted: the
// old data is a folder, and without a data path there is none).
func (a *Application) studioConversionMarks() (convert.Marks, error) {
	switch {
	case a.authDB != nil:
		return convert.NewGORMMarks(a.authDB)
	case a.applicationConfig.DataPath != "":
		return convert.NewJSONMarks(filepath.Join(a.applicationConfig.DataPath, "chats", "conversion"))
	}
	return nil, errors.New("no database and no data path")
}

// tellConversion gives each user with news one notification. The news of a run
// are what it converted or dropped for the first time and the failures that are
// new; an item that cannot convert, and fails or is dropped again at each start,
// says nothing after the first time.
func (a *Application) tellConversion(ctx context.Context, rep convert.Report) {
	if a.notifier == nil {
		return
	}
	news := convert.Report{At: rep.At, Items: rep.Notable}
	for _, user := range news.Users() {
		c := news.ForUser(user).Counts()
		look := c[convert.StatusFailed] + c[convert.StatusDropped]
		_, err := a.notifier.Add(ctx, notify.Notification{
			Principal: studioPrincipal(user), Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Source: notify.SourceSystem,
			Title: "Your old agents, skills and chats were converted",
			Body:  fmt.Sprintf("%d items converted, %d need a look. Converted triggers and connectors are switched off.", c[convert.StatusConverted], look),
			Link:  studioConversionLink, Created: time.Now().UTC(),
		})
		if err != nil {
			xlog.Warn("Chats: could not tell a user about the conversion", "error", err)
		}
	}
}

func studioPrincipal(user string) string {
	if user == "" {
		return studio.AnonymousPrincipal
	}
	return user
}

// studioTargets puts converted things into the services of the chats.
type studioTargets struct {
	a   *Application
	svc *studio.Service
}

var _ convert.Targets = studioTargets{}

func (t studioTargets) UserExists(ctx context.Context, user string) (bool, error) {
	if t.a.authDB == nil {
		return user == "", nil
	}
	var n int64
	err := t.a.authDB.WithContext(ctx).Model(&auth.User{}).Where("id = ?", user).Count(&n).Error
	return n > 0, err
}

func (t studioTargets) Collections(ctx context.Context, user string) ([]string, error) {
	if t.a.CollectionsService() == nil {
		return nil, convert.ErrCollectionsUnavailable
	}
	names, err := studioCollections{t.a}.List(ctx, user)
	if errors.Is(err, studio.ErrNoCollection) {
		return nil, nil // the user has no collections feature: there is no grant to make
	}
	return names, err
}

func (t studioTargets) SaveAgent(ctx context.Context, user string, in convert.AgentIn) (string, error) {
	ag, err := t.svc.SaveAgent(ctx, user, agents.Agent{Name: in.Name, Description: in.Description, Instructions: in.Instructions,
		Model: in.Model, Collections: in.Collections, Skills: in.Skills, MCPServers: connectorRefs(in.Connectors)})
	if errors.Is(err, agents.ErrNameTaken) {
		return "", convert.ErrNameTaken
	}
	return ag.ID, invalid(err)
}

func (t studioTargets) CreateTrigger(ctx context.Context, user string, in convert.TriggerIn) error {
	h := t.svc.Triggers()
	if h == nil {
		return studio.ErrTriggersOff
	}
	// The trigger service allows two triggers of one name; a conversion does
	// not make that confusion, so it asks for a new name instead.
	mine, err := h.ListTriggers(ctx, user)
	if err != nil {
		return err
	}
	for _, m := range mine {
		if strings.EqualFold(strings.TrimSpace(m.Name), strings.TrimSpace(in.Name)) {
			return convert.ErrNameTaken
		}
	}
	_, err = h.CreateTrigger(ctx, user, studio.TriggerInput{Name: in.Name, Prompt: in.Prompt, Kind: triggers.KindSchedule,
		Schedule: in.Schedule, TZ: in.TZ, Model: in.Model, AgentID: in.AgentID, Enabled: false})
	return invalid(err)
}

func (t studioTargets) skillActor(user string, shared bool) string {
	if shared {
		return files.AdminPrincipal
	}
	return studioPrincipal(user)
}

func (t studioTargets) layer(shared bool) skills.Layer {
	if shared {
		return skills.LayerShared
	}
	return skills.LayerPersonal
}

func (t studioTargets) SkillExists(ctx context.Context, user string, shared bool, name string) (bool, error) {
	_, _, err := t.svc.Files().ReadSkill(ctx, t.skillActor(user, shared), t.layer(shared), name)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, files.ErrUnavailable):
		return false, err
	}
	return false, nil // a skill that cannot be read is one we may write
}

func (t studioTargets) WriteSkill(ctx context.Context, user string, shared bool, name, description, body string) error {
	if !shared {
		// A user who has not opened the chats has no home folder yet.
		if err := t.svc.Files().EnsureHome(ctx, t.skillActor(user, shared)); err != nil && !errors.Is(err, files.ErrUnavailable) {
			return err
		}
	}
	return invalid(t.svc.Files().WriteSkill(ctx, t.skillActor(user, shared), t.layer(shared), name, description, body))
}

func (t studioTargets) ImportChat(ctx context.Context, user string, in convert.ChatIn) error {
	entries := make([]studio.ImportedEntry, 0, len(in.Entries))
	for _, e := range in.Entries {
		entries = append(entries, studio.ImportedEntry{Role: e.Role, Text: e.Text, At: e.At})
	}
	_, err := t.svc.ImportChat(ctx, user, in.Title, in.Model, in.Created, in.Updated, entries)
	return err
}

// DiscardChat deletes what an import that a crash cut short left: the chats of
// the user with the title and the creation time the import was given.
func (t studioTargets) DiscardChat(ctx context.Context, user, title string, created time.Time) error {
	chats, err := t.svc.ListChats(ctx, user, 0)
	if err != nil {
		return err
	}
	for _, c := range chats {
		if c.Title == title && c.Created.UnixMilli() == created.UnixMilli() {
			if err := t.svc.Delete(ctx, user, c.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func connectorRefs(ids []string) []string {
	var out []string
	for _, id := range ids {
		out = append(out, mcpconns.Prefix+id)
	}
	return out
}

func (t studioTargets) IsAdmin(ctx context.Context, user string) (bool, error) {
	return t.a.studioIsAdmin(ctx, user), nil
}

// CreateMCPConnector makes a switched-off connector of the user. A connector
// starts off so that nothing the old agent did runs until its owner has looked
// at the address and turned it on.
func (t studioTargets) CreateMCPConnector(ctx context.Context, user string, in convert.MCPIn) (string, error) {
	svc := t.a.studioMCPConns
	if svc == nil {
		return "", errors.New("MCP connectors are not available")
	}
	mi := mcpconns.Input{Name: in.Name, Transport: in.Transport, URL: in.URL, Command: in.Command, Args: in.Args, Enabled: false}
	if in.Token != "" {
		mi.Token = &in.Token
	}
	if len(in.Env) > 0 {
		mi.Env = &in.Env
	}
	c, err := svc.Create(ctx, user, mi)
	switch {
	case errors.Is(err, mcpconns.ErrNameTaken):
		return "", convert.ErrNameTaken
	case errors.Is(err, mcpconns.ErrInvalid):
		return "", fmt.Errorf("%w: %s", convert.ErrInvalid, strings.TrimPrefix(err.Error(), mcpconns.ErrInvalid.Error()+": "))
	case errors.Is(err, mcpconns.ErrForbidden):
		return "", fmt.Errorf("%w: %s", convert.ErrInvalid, strings.TrimPrefix(err.Error(), mcpconns.ErrForbidden.Error()+": "))
	}
	return c.ID, err
}

// CreateConnector makes a switched-off binding of the user, through the same
// service as the Connectors page, so the token is checked, sealed and never
// returned. It starts off so that the bot answers nobody until its owner has
// read the allowlist and turned it on.
func (t studioTargets) CreateConnector(ctx context.Context, user string, in convert.ConnectorIn) (string, error) {
	conns := t.svc.Connectors()
	if conns == nil {
		return "", convert.ErrConnectorsUnavailable
	}
	kinds, err := conns.ConnectorKinds(ctx, user)
	if err != nil {
		return "", fmt.Errorf("%w: the add-ons could not be listed", convert.ErrConnectorsUnavailable)
	}
	if !slices.ContainsFunc(kinds, func(k studio.ConnectorKind) bool { return k.ID == in.Kind }) {
		return "", fmt.Errorf("%w: the %s add-on is not installed or not running", convert.ErrConnectorsUnavailable, in.Kind)
	}
	info, err := conns.CreateConnector(ctx, user, studio.ConnectorInput{Kind: in.Kind, Name: in.Name, Token: in.Token,
		AgentID: in.AgentID, Allow: in.Allow, Enabled: false})
	if err != nil {
		if errors.Is(err, studio.ErrConnectorsOff) {
			return "", convert.ErrConnectorsUnavailable
		}
		return "", invalid(err)
	}
	return info.ID, nil
}

// invalid marks an error that says the item is not valid for the service, so the
// conversion drops the item with the reason instead of trying it at each start.
func invalid(err error) error {
	switch {
	case errors.Is(err, agents.ErrInvalid), errors.Is(err, files.ErrBadSkill), errors.Is(err, studio.ErrBadTrigger),
		errors.Is(err, studio.ErrTooManyTriggers), errors.Is(err, studio.ErrBadSkillName), errors.Is(err, connectors.ErrInvalid):
		return fmt.Errorf("%w: %s", convert.ErrInvalid, err)
	}
	return err
}
