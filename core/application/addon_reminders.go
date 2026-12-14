// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// AddonReminderStore returns the store of the add-on reminders. As the store
// of the delegations, it is created once, lives in the account database when
// there is one and in a file of the one local owner otherwise, and an error is
// cached.
func (a *Application) AddonReminderStore() (reminders.Store, error) {
	a.addonReminderOnce.Do(func() {
		if db := a.authDB; db != nil {
			s, err := reminders.NewGormStore(db)
			if err != nil {
				a.addonReminderErr = fmt.Errorf("open the add-on reminder tables: %w", err)
				return
			}
			a.addonReminders = s
			return
		}
		path := ""
		if dp := a.applicationConfig.DataPath; dp != "" {
			path = filepath.Join(dp, "addon-reminders.json")
		} else {
			xlog.Warn("No data path and no account database: add-on reminders are kept in memory only and do not survive a restart")
		}
		s, err := reminders.NewFileStore(path)
		if err != nil {
			a.addonReminderErr = fmt.Errorf("open the add-on reminders file %q: %w", path, err)
			return
		}
		a.addonReminders = s
	})
	return a.addonReminders, a.addonReminderErr
}

// addonReminderIngest takes the reports of reminder sources, nil while the
// records are unavailable: the add-on is then told to report again.
func (a *Application) addonReminderIngest() *reminders.Ingest {
	store, err := a.AddonReminderStore()
	if err != nil {
		xlog.Warn("The add-on reminders are unavailable", "error", err)
		return nil
	}
	in := &reminders.Ingest{Store: store}
	if n := a.notifier; n != nil {
		in.Withdraw = (&reminders.Runner{Store: store, Inbox: n}).Withdraw
	}
	return in
}

// AddonReminderRunner is the runner that sends the add-on reminders, nil
// unless this process is the add-on owner and runs it.
func (a *Application) AddonReminderRunner() *reminders.Runner {
	a.addonReminderMu.Lock()
	defer a.addonReminderMu.Unlock()
	return a.addonReminderRunner
}

// newAddonReminderRunner is nil without the access policy, which only the
// add-on owner holds, so a deployment has one runner.
func (a *Application) newAddonReminderRunner() *reminders.Runner {
	if a.addonPolicy == nil || a.notifier == nil {
		return nil
	}
	store, err := a.AddonReminderStore()
	if err != nil {
		xlog.Warn("The add-on reminders are not sent: their store is unavailable", "error", err)
		return nil
	}
	return &reminders.Runner{Store: store, Host: addonReminderHost{a: a}, Inbox: a.notifier}
}

// StartAddonReminders starts the runner. Call it once the notification center
// and the connectors exist. It does nothing on a process that is not the
// add-on owner, or when the runner already runs.
func (a *Application) StartAddonReminders() {
	a.addonReminderMu.Lock()
	defer a.addonReminderMu.Unlock()
	if a.addonReminderRunner != nil {
		return
	}
	r := a.newAddonReminderRunner()
	if r == nil {
		return
	}
	ctx, cancel := context.WithCancel(a.backgroundContext())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	a.addonReminderRunner = r
	a.addonReminderStop = func() {
		cancel()
		<-done
	}
}

// stopAddonReminders ends the runner and waits for its pass.
func (a *Application) stopAddonReminders() {
	a.addonReminderMu.Lock()
	stop := a.addonReminderStop
	a.addonReminderMu.Unlock()
	if stop != nil {
		stop()
	}
}

// AddonReminderConsent is where a person allows an add-on to remind them, as
// the runner will read it.
func (a *Application) AddonReminderConsent(ctx context.Context, user, addonID string) (reminders.Consent, error) {
	return addonReminderHost{a: a}.Consent(ctx, user, addonID, reminders.PurposeReminders)
}

// WithdrawAddonReminders removes the notices of a person about one resource.
// Every process with accounts reaches the inbox, so it needs no runner.
func (a *Application) WithdrawAddonReminders(ctx context.Context, s reminders.Setting) error {
	store, err := a.AddonReminderStore()
	if err != nil {
		return err
	}
	if a.notifier == nil {
		return nil
	}
	return (&reminders.Runner{Store: store, Inbox: a.notifier}).WithdrawPerson(ctx, s)
}

// addonReminderTester sends the test reminders on the owner, which alone has
// the runner.
type addonReminderTester struct{ a *Application }

func (t addonReminderTester) TestReminder(ctx context.Context, actor contract.Actor, addonID, resource string) (gateway.ReminderTestResult, error) {
	r := t.a.AddonReminderRunner()
	// The person is the caller of the signed request, never an argument.
	user := addonWorkspacePrincipal(t.a.authDB != nil)(actor)
	if r == nil || user == "" {
		return gateway.ReminderTestResult{}, gateway.ErrUnavailable
	}
	got, err := r.TestFor(ctx, user, addonID, resource)
	if err != nil {
		xlog.Warn("The test reminder was not sent", "addon", addonID, "error", err)
		return gateway.ReminderTestResult{}, gateway.ErrUnavailable
	}
	return gateway.ReminderTestResult{Inbox: got.Inbox, Connections: got.Chats, NotSaved: got.NotSaved,
		RetryAfterSeconds: int(math.Ceil(got.RetryAfter.Seconds()))}, nil
}

// reminderAddons and reminderNames are what reminders need of the add-on
// manager and of the resource service.
type (
	reminderAddons interface {
		EnabledApps(ctx context.Context) ([]apps.App, error)
		ReminderSources(ctx context.Context, addonID string) (installed, declares bool, err error)
	}
	reminderNames interface {
		Name(ctx context.Context, actor contract.Actor, key policy.ResourceKey) (string, error)
	}
)

var errNoAddonManager = errors.New("add-ons are off")

// addonReminderHost answers the runner from the records of this server, read
// again at each question: nothing a person lost is remembered. The host of one
// pass (see ForPass) asks once for the enabled add-ons and once for each person
// and add-on whether they may use it, and is dropped with the pass.
type addonReminderHost struct {
	a    *Application
	pass *reminderPass
}

// reminderPass is what one pass has read. Only the goroutine of the pass uses
// it. A question that failed is asked again.
type reminderPass struct {
	apps   []apps.App
	listed bool
	mayUse map[[2]string]error // by person and add-on: nil or a refusal
}

var _ reminders.PassHost = addonReminderHost{}

func (h addonReminderHost) ForPass() reminders.Host {
	h.pass = &reminderPass{mayUse: map[[2]string]error{}}
	return h
}

func (h addonReminderHost) enabledApps(ctx context.Context) ([]apps.App, error) {
	if h.pass != nil && h.pass.listed {
		return h.pass.apps, nil
	}
	m, err := h.addons()
	if err != nil {
		return nil, err
	}
	list, err := m.EnabledApps(ctx)
	if err == nil && h.pass != nil {
		h.pass.apps, h.pass.listed = list, true
	}
	return list, err
}

func (h addonReminderHost) mayUse(ctx context.Context, user, addonID string) error {
	if h.pass == nil {
		return h.a.addonOwnerMayUse(ctx, user, addonID)
	}
	key := [2]string{user, addonID}
	if err, ok := h.pass.mayUse[key]; ok {
		return err
	}
	err := h.a.addonOwnerMayUse(ctx, user, addonID)
	if err == nil || errors.Is(err, connectors.ErrForbidden) {
		h.pass.mayUse[key] = err
	}
	return err
}

func (h addonReminderHost) addons() (reminderAddons, error) {
	if h.a.addonReminderAddons != nil {
		return h.a.addonReminderAddons, nil
	}
	if m := h.a.addonManager; m != nil {
		return m, nil
	}
	return nil, errNoAddonManager
}

func (h addonReminderHost) Access(ctx context.Context, user, addonID, resource string) (reminders.Access, error) {
	role, ok, err := h.a.addonPolicy.StoredRole(user, policy.ResourceKey{AddonID: addonID, ResourceID: resource})
	switch {
	case err != nil:
		return 0, err
	case !ok || role == "":
		return reminders.AccessGone, nil
	}
	switch err := h.mayUse(ctx, user, addonID); {
	case errors.Is(err, connectors.ErrForbidden):
		return reminders.AccessWithheld, nil
	case err != nil:
		return 0, err
	}
	if _, enabled, err := h.Facts(ctx, addonID); err != nil {
		return 0, err
	} else if !enabled {
		return reminders.AccessPaused, nil
	}
	return reminders.AccessOK, nil
}

// Consent is the inbox permission of the person's delegation and its
// connections that carry the purpose, with the checks of connector.notify: the
// person holds the connectors feature, and the connection is theirs, on, and
// has a chat.
func (h addonReminderHost) Consent(ctx context.Context, user, addonID, purpose string) (reminders.Consent, error) {
	var out reminders.Consent
	store, err := h.a.AddonDelegationsStore()
	if err != nil {
		return out, err
	}
	d, ok, err := store.Get(ctx, user, addonID)
	if err != nil || !ok {
		return out, err
	}
	d = d.ForReminders()
	out.Inbox = d.InboxAllowed()
	if db := h.a.authDB; db != nil {
		may, err := addonFeatureAccess(db.WithContext(ctx), user, auth.FeatureConnectors)
		if err != nil {
			// Not a refusal: the person is left for a later pass.
			return reminders.Consent{}, fmt.Errorf("read the features of the account: %w", err)
		}
		if !may {
			return out, nil
		}
	}
	for _, c := range d.Connections() {
		if !c.Automatic() || !c.Carries(purpose) {
			continue
		}
		b, err := h.a.delegatedBinding(ctx, c.Binding)
		switch {
		case errors.Is(err, hostops.ErrNotFound):
			continue
		case err != nil:
			return reminders.Consent{}, err
		case b.Owner == user && b.Enabled && b.NotifyChat != "":
			out.Chats = append(out.Chats, c.Binding)
		}
	}
	return out, nil
}

func (h addonReminderHost) Facts(ctx context.Context, addonID string) (hostops.AddonFacts, bool, error) {
	list, err := h.enabledApps(ctx)
	if err != nil {
		return hostops.AddonFacts{}, false, err
	}
	facts, ok := factsOf(list, addonID)
	return facts, ok, nil
}

func (h addonReminderHost) ResourceName(ctx context.Context, user, addonID, resource string) (string, error) {
	if h.a.addonResources == nil {
		return "", errNoAddonManager
	}
	// No request here: a named person is read as in a chat turn.
	actor := contract.Actor{UserID: user, CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
	if h.a.addonPolicy.Mode() == policy.ModeLocalOwner {
		actor = contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}
	}
	return h.a.addonResources.Name(ctx, actor, policy.ResourceKey{AddonID: addonID, ResourceID: resource})
}

// Send posts a reminder. The runner logs the error, and a connector may quote
// the message in its own, so only fixed errors leave here.
func (h addonReminderHost) Send(ctx context.Context, binding, text string, actions []contract.MessageAction, hintKey string) error {
	c := h.a.studioConnectors
	if c == nil {
		return errors.New("connectors are off on this server")
	}
	err := c.PostReminder(ctx, binding, text, actions, hintKey)
	for _, known := range []error{studio.ErrBindingOff, studio.ErrOutboxFull} {
		if errors.Is(err, known) {
			return known
		}
	}
	if err != nil {
		return errors.New("the connection did not take the reminder")
	}
	return nil
}

// EveryoneIsOwner is true without accounts, and with one local owner: every
// call of an add-on then carries that owner, so it can name no account, and a
// thing is for each person who saved reminders for its resource.
func (h addonReminderHost) EveryoneIsOwner() bool {
	return h.a.authDB == nil || h.a.AddonOwnershipMode() == auth.AddonModeLocalOwner
}

func (h addonReminderHost) ResourceGone(_ context.Context, addonID, resource string) (bool, error) {
	_, ok, err := h.a.addonPolicy.StoredRole("", policy.ResourceKey{AddonID: addonID, ResourceID: resource})
	if errors.Is(err, policy.ErrUnavailable) {
		// Being created or deleted: ask again at a later pass.
		return false, nil
	}
	return !ok && err == nil, err
}

func (h addonReminderHost) Reminds(ctx context.Context, addonID string) (bool, error) {
	m, err := h.addons()
	if err != nil {
		return false, err
	}
	installed, declares, err := m.ReminderSources(ctx, addonID)
	// The records of an add-on that is not installed go with its uninstall.
	return !installed || declares, err
}
