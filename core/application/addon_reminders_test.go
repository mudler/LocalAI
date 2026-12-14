// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// reminderAddonsFake is the installed add-ons as reminders see them.
type reminderAddonsFake struct {
	disabled map[string]bool
	silent   map[string]bool // installed with no reminder source
	listed   int             // reads of the enabled add-ons
}

func (f *reminderAddonsFake) EnabledApps(context.Context) ([]apps.App, error) {
	f.listed++
	var out []apps.App
	for _, id := range []string{"notes", "other"} {
		out = append(out, apps.App{ID: id, Title: "Notes", Enabled: !f.disabled[id]})
	}
	return out, nil
}

func (f *reminderAddonsFake) ReminderSources(_ context.Context, id string) (bool, bool, error) {
	return true, !f.silent[id], nil
}

type reminderNamesFake struct{ actors []contract.Actor }

func (f *reminderNamesFake) Name(_ context.Context, actor contract.Actor, _ policy.ResourceKey) (string, error) {
	f.actors = append(f.actors, actor)
	return "Shopping", nil
}

// reminderChats is a connector platform that keeps what it is asked to send.
type reminderChats struct {
	mu   sync.Mutex
	sent []contract.ConnectorRequest
	fail bool
	hang bool // answers only when the context ends
}

func (t *reminderChats) Kinds(context.Context) ([]studio.ConnectorKind, error) {
	return []studio.ConnectorKind{{AddonID: "chatty", ConnectorKind: contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPush}}}, nil
}

func (t *reminderChats) Call(ctx context.Context, _ studio.ConnectorCallScope, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	if t.hang && req.Op == contract.ConnectorOpSend {
		<-ctx.Done()
		return contract.ConnectorResponse{}, ctx.Err()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if req.Op != contract.ConnectorOpSend {
		return contract.ConnectorResponse{BotID: "bot", BotUsername: "bot"}, nil
	}
	if t.fail {
		// A platform that quotes the message in its refusal.
		return contract.ConnectorResponse{Error: &contract.ConnectorError{Code: "failed", Message: "cannot send " + req.Text}}, nil
	}
	t.sent = append(t.sent, req)
	return contract.ConnectorResponse{MessageID: "1"}, nil
}

func (t *reminderChats) messages() []contract.ConnectorRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]contract.ConnectorRequest(nil), t.sent...)
}

var _ = Describe("add-on reminders on the owner", func() {
	var (
		ctx    context.Context
		app    *Application
		addons *reminderAddonsFake
		names  *reminderNamesFake
		runner *reminders.Runner
		now    time.Time
		key    policy.ResourceKey
		alice  = contract.Actor{UserID: "alice", CredentialID: "k", Mode: "named-user"}
	)
	due := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	newPolicy := func(mode policy.Mode) *policy.Policy {
		s, err := policy.OpenStore(filepath.Join(realTempDir(), "policy"), mode)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(s.Close)
		return policy.New(s, policy.Options{
			Revalidate:      func(context.Context, contract.Actor) error { return nil },
			CreateAuthority: func(context.Context, contract.Actor, string) error { return nil },
		})
	}
	create := func(actor contract.Actor, addonID string) policy.ResourceKey {
		k, err := app.addonPolicy.Create(ctx, actor, addonID, func(context.Context, policy.ResourceKey) error { return nil })
		Expect(err).NotTo(HaveOccurred())
		return k
	}
	notifier := func() *notify.Service {
		rows, err := notify.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		return notify.NewService(notify.Options{Store: rows, Clock: func() time.Time { return now }})
	}
	account := func(id string) {
		Expect(app.authDB.Create(&auth.User{ID: id, Name: id, Email: id + "@example.test", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(app.authDB.Create(&auth.UserPermission{ID: "perm-" + id, UserID: id,
			Permissions: auth.PermissionMap{auth.FeatureAddons: true, auth.FeatureConnectors: true}}).Error).To(Succeed())
	}
	allow := func(user, addonID string, conns ...delegations.Connection) {
		ds, err := app.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		binding := ""
		if len(conns) > 0 {
			binding = conns[0].Binding
		}
		_, err = ds.Put(ctx, user, addonID, binding, "", now)
		Expect(err).NotTo(HaveOccurred())
		_, err = ds.SetAgents(ctx, user, addonID, nil, now, delegations.AllowInbox(), delegations.WithConnections(conns))
		Expect(err).NotTo(HaveOccurred())
	}
	records := func() reminders.Store {
		s, err := app.AddonReminderStore()
		Expect(err).NotTo(HaveOccurred())
		return s
	}
	choose := func(user, addonID, resource string) {
		Expect(records().PutSetting(ctx, reminders.Setting{User: user, Addon: addonID, Resource: resource, Saved: true,
			AtTime: true, Zone: "UTC", Language: "en", ResourceName: "Saved", SavedAt: now})).To(Succeed())
	}
	// report goes through events.emit as this server wires it.
	report := func(level privacy.Level, addonID, resource, lifecycle, id, title string, people ...string) string {
		decl := contract.EventDeclaration{Type: "notes.note." + lifecycle, Lifecycle: lifecycle, Key: "id", Title: "title"}
		if lifecycle != contract.EventDeleted {
			decl.Anchor, decl.Recipients, decl.Detail = &contract.EventAnchor{Time: "due"}, "people", "place"
		}
		h := app.addonEventHost()
		h.addons = func() eventAddons { return &fakeEventAddons{decl: &decl, sources: true} }
		h.triggers = func() eventTriggers { return nil }
		// A report is stamped with the time it arrives, and nothing is sent
		// for a time before that stamp: it needs the clock of the runner.
		wired := h.reminders
		h.reminders = func() *reminders.Ingest {
			in := wired()
			in.Now = func() time.Time { return now }
			return in
		}
		body, err := json.Marshal(map[string]any{"id": id, "title": title, "place": title + " place", "due": due.Format(time.RFC3339), "people": people})
		Expect(err).NotTo(HaveOccurred())
		out, err := h.Emit(ctx, hostops.EmitCall{AddonID: addonID, ResourceID: resource, OwnerID: "alice", CredentialID: "k",
			Mode: "named-user", Type: decl.Type, Payload: body, Privacy: level, State: lifecycle != contract.EventDeleted})
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	note := func(id string, people ...string) {
		report(privacy.Normal, "notes", key.ResourceID, contract.EventUpdated, id, "Title "+id, people...)
	}
	rows := func(user string) []notify.Notification {
		list, err := app.notifier.List(ctx, user, false, 50)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	pass := func(when time.Time) {
		now = when
		Expect(runner.Pass(ctx)).To(Succeed())
	}
	start := func() {
		runner = app.newAddonReminderRunner()
		Expect(runner).NotTo(BeNil())
		runner.Now = func() time.Time { return now }
	}

	BeforeEach(func() {
		ctx = context.Background()
		now = due.Add(-24 * time.Hour)
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		addons = &reminderAddonsFake{disabled: map[string]bool{}, silent: map[string]bool{}}
		names = &reminderNamesFake{}
		app = &Application{authDB: db, applicationConfig: &config.ApplicationConfig{Context: ctx, DataPath: GinkgoT().TempDir()},
			addonReminderAddons: addons, addonResources: names}
		app.addonPolicy = newPolicy(policy.ModeNamedUser)
		app.notifier = notifier()
		account("alice")
		account("bob")
		key = create(alice, "notes")
		Expect(app.addonPolicy.SetGrant(ctx, alice, key, "bob", policy.RoleViewer)).To(Succeed())
		allow("alice", "notes")
		allow("bob", "notes")
		choose("alice", "notes", key.ResourceID)
		choose("bob", "notes", key.ResourceID)
		start()
	})

	It("reminds the owner and a viewer, stops for the viewer after the grant is removed", func() {
		note("a", "alice", "bob")
		pass(due)
		Expect(rows("alice")).To(HaveLen(1))
		Expect(rows("bob")).To(HaveLen(1))
		Expect(rows("bob")[0].Body).To(ContainSubstring("Shopping"))
		Expect(names.actors).To(ContainElement(contract.Actor{UserID: "bob", CredentialID: auth.AddonChatsCredential, Mode: "named-user"}))

		Expect(app.addonPolicy.Revoke(ctx, alice, key, "bob")).To(Succeed())
		note("b", "alice", "bob")
		pass(due.Add(time.Minute))
		Expect(rows("bob")).To(BeEmpty())
		Expect(rows("alice")).To(HaveLen(2))
		_, found, err := records().Setting(ctx, "bob", "notes", key.ResourceID)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	DescribeTable("gives a person nothing after they may not use the add-on",
		func(take func(*gorm.DB) error) {
			note("a", "alice", "bob")
			pass(due)
			Expect(rows("bob")).To(HaveLen(1))
			Expect(take(app.authDB)).To(Succeed())
			note("b", "alice", "bob")
			pass(due.Add(time.Minute))
			Expect(rows("bob")).To(BeEmpty())
			Expect(rows("alice")).To(HaveLen(2))
		},
		Entry("the account is disabled", func(db *gorm.DB) error {
			return db.Model(&auth.User{}).Where("id = ?", "bob").Update("status", auth.StatusDisabled).Error
		}),
		Entry("the add-ons feature is taken away", func(db *gorm.DB) error {
			return db.Model(&auth.UserPermission{}).Where("user_id = ?", "bob").
				Update("permissions", auth.PermissionMap{}).Error
		}),
		Entry("the add-on is taken off the list of the account", func(db *gorm.DB) error {
			_, _, err := auth.UpdateAddonAllowlist(db, "bob", auth.AddonAllowlist{Enabled: true, Addons: []string{"other"}})
			return err
		}),
	)

	It("keeps no title of a person who turned reminders off before losing access", func() {
		note("a", "alice", "bob")
		pass(due)
		Expect(rows("bob")).To(HaveLen(1))
		off := reminders.Setting{User: "bob", Addon: "notes", Resource: key.ResourceID, Dismissed: true}
		Expect(records().PutSetting(ctx, off)).To(Succeed())
		Expect(app.WithdrawAddonReminders(ctx, off)).To(Succeed())
		Expect(rows("bob")).To(BeEmpty())
		Expect(app.addonPolicy.Revoke(ctx, alice, key, "bob")).To(Succeed())
		note("b", "alice", "bob")
		pass(due.Add(time.Minute))
		Expect(rows("bob")).To(BeEmpty())
	})

	It("reminds the signed-in people of a host with one local owner", func() {
		app.addonPolicy = newPolicy(policy.ModeLocalOwner)
		app.applicationConfig.Addons.OwnershipMode = auth.AddonModeLocalOwner
		local := contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}
		key = create(local, "notes")
		choose("bob", "notes", key.ResourceID)
		start()
		// Every call of the add-on carries the one local owner, so that is
		// the person it can name.
		note("a", auth.AddonLocalOwnerID)
		pass(due)
		Expect(rows("bob")).To(HaveLen(1))
		app.addonReminderRunner = runner
		got, err := addonReminderTester{app}.TestReminder(ctx, contract.Actor{UserID: "bob", CredentialID: "session:b", Mode: auth.AddonModeNamedUser}, "notes", key.ResourceID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Inbox).To(BeTrue())
	})

	It("sends a test for the caller on the owner only", func() {
		bob := contract.Actor{UserID: "bob", CredentialID: "session:b", Mode: auth.AddonModeNamedUser}
		tester := addonReminderTester{app}
		_, err := tester.TestReminder(ctx, bob, "notes", key.ResourceID)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		app.addonReminderRunner = runner
		got, err := tester.TestReminder(ctx, bob, "notes", key.ResourceID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(gateway.ReminderTestResult{Inbox: true}))
		Expect(rows("bob")).To(HaveLen(1))
		Expect(rows("alice")).To(BeEmpty())
		Expect(app.AddonReminderConsent(ctx, "bob", "notes")).To(Equal(reminders.Consent{Inbox: true}))
	})

	It("gives a person nothing after they stop allowing the add-on to notify", func() {
		note("a", "alice", "bob")
		ds, err := app.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		_, err = ds.SetAgents(ctx, "bob", "notes", nil, now.Add(time.Second))
		Expect(err).NotTo(HaveOccurred())
		pass(due)
		Expect(rows("bob")).To(BeEmpty())
		Expect(rows("alice")).To(HaveLen(1))
	})

	It("sends nothing while the add-on is disabled, and keeps the records", func() {
		note("a", "alice")
		addons.disabled["notes"] = true
		pass(due)
		Expect(rows("alice")).To(BeEmpty())
		Expect(records().Things(ctx, "notes", key.ResourceID)).To(HaveLen(1))
		addons.disabled["notes"] = false
		pass(due.Add(time.Minute))
		Expect(rows("alice")).To(HaveLen(1))
	})

	It("takes back the notice of a thing that the add-on reports as deleted", func() {
		note("a", "alice")
		pass(due)
		Expect(rows("alice")).To(HaveLen(1))
		report(privacy.Normal, "notes", key.ResourceID, contract.EventDeleted, "a", "")
		Expect(rows("alice")).To(BeEmpty())
		// Safe to repeat.
		report(privacy.Normal, "notes", key.ResourceID, contract.EventDeleted, "a", "")
	})

	It("gives nothing about another add-on's resource", func() {
		allow("alice", "other")
		choose("alice", "other", key.ResourceID)
		report(privacy.Normal, "other", key.ResourceID, contract.EventUpdated, "x", "Foreign", "alice")
		pass(due)
		Expect(rows("alice")).To(BeEmpty())
		Expect(records().Things(ctx, "other", key.ResourceID)).To(BeEmpty())
	})

	It("reads the enabled add-ons once in a pass, and again in the next", func() {
		note("a", "alice", "bob")
		addons.listed = 0
		pass(due)
		Expect(rows("alice")).NotTo(BeEmpty())
		Expect(rows("bob")).NotTo(BeEmpty())
		Expect(addons.listed).To(Equal(1))
		addons.disabled["notes"] = true
		note("b", "alice")
		before := len(rows("alice"))
		pass(due.Add(time.Minute))
		Expect(addons.listed).To(Equal(2))
		Expect(rows("alice")).To(HaveLen(before))
	})

	It("removes the records of a deleted resource at the next pass", func() {
		note("a", "alice", "bob")
		pass(due)
		Expect(app.addonPolicy.BeginDelete(ctx, alice, key, "op")).To(Succeed())
		// A deletion can still be undone: nothing is sent and nothing removed.
		Expect(runner.Pass(ctx)).To(Succeed())
		Expect(records().Things(ctx, "notes", key.ResourceID)).To(HaveLen(1))
		Expect(app.addonPolicy.ConfirmDelete(key)).To(Succeed())
		Expect(app.addonPolicy.FinishDelete(key)).To(Succeed())
		pass(due.Add(time.Minute))
		Expect(records().Addons(ctx)).To(BeEmpty())
		Expect(rows("alice")).To(BeEmpty())
		Expect(rows("bob")).To(BeEmpty())
	})

	It("removes the records of an add-on that no longer declares a reminder source", func() {
		note("a", "alice")
		pass(due)
		addons.silent["notes"] = true
		pass(due.Add(time.Minute))
		Expect(records().Addons(ctx)).To(BeEmpty())
		Expect(rows("alice")).To(BeEmpty())
	})

	It("removes a user's records with the account, and an add-on's with the uninstall", func() {
		note("a", "alice", "bob")
		pass(due)
		Expect(records().Marks(ctx, "bob", "notes", key.ResourceID)).NotTo(BeEmpty())
		Expect(auth.DeleteUserCascade(app.authDB, "bob")).To(Succeed())
		Expect(records().Marks(ctx, "bob", "notes", key.ResourceID)).To(BeEmpty())
		_, found, err := records().Setting(ctx, "bob", "notes", key.ResourceID)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())

		ds, err := app.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		uninstall := addonRecords{Store: ds, a: app}
		Expect(records().PutSetting(ctx, reminders.Setting{User: "alice", Addon: "gone", Resource: "r"})).To(Succeed())
		Expect(uninstall.Addons(ctx)).To(ContainElement("gone"))
		Expect(uninstall.DeleteAddon(ctx, "notes")).To(Succeed())
		Expect(records().Addons(ctx)).To(Equal([]string{"gone"}))
		Expect(records().Things(ctx, "notes", key.ResourceID)).To(BeEmpty())
		Expect(rows("alice")).To(BeEmpty())
	})

	It("removes the other records of an add-on when the reminder store does not open", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "addon-reminders.json"), []byte("{broken"), 0o600)).To(Succeed())
		app = &Application{applicationConfig: &config.ApplicationConfig{Context: ctx, DataPath: dir}}
		app.notifier = notifier()
		allow(studio.AnonymousPrincipal, "notes")
		_, _, err := app.notifier.Upsert(ctx, notify.Notification{Principal: studio.AnonymousPrincipal, Key: "k", Origin: "left",
			Source: notify.SourceAddon, Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Title: "t"}, notify.ModeKeyed)
		Expect(err).NotTo(HaveOccurred())
		ds, err := app.AddonDelegationsStore()
		Expect(err).NotTo(HaveOccurred())
		uninstall := addonRecords{Store: ds, a: app}

		ids, err := uninstall.Addons(ctx)
		Expect(err).To(HaveOccurred())
		Expect(ids).To(ConsistOf("notes", "left"))
		Expect(uninstall.DeleteAddon(ctx, "notes")).NotTo(Succeed())
		Expect(uninstall.DeleteAddon(ctx, "left")).NotTo(Succeed())
		_, found, err := ds.Get(ctx, studio.AnonymousPrincipal, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
		Expect(rows(studio.AnonymousPrincipal)).To(BeEmpty())
	})

	It("treats every thing as the local owner's without accounts", func() {
		app = &Application{applicationConfig: &config.ApplicationConfig{Context: ctx, DataPath: GinkgoT().TempDir()},
			addonReminderAddons: addons, addonResources: names}
		app.addonPolicy = newPolicy(policy.ModeLocalOwner)
		app.notifier = notifier()
		start()
		owner := contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: "local-owner"}
		key = create(owner, "notes")
		allow(studio.AnonymousPrincipal, "notes")
		choose(studio.AnonymousPrincipal, "notes", key.ResourceID)
		note("a", "somebody-else")
		pass(due)
		Expect(rows(studio.AnonymousPrincipal)).To(HaveLen(1))
		Expect(names.actors).To(ContainElement(owner))
	})

	It("runs the runner on the add-on owner only", func() {
		frontend := &Application{applicationConfig: &config.ApplicationConfig{Context: ctx, DataPath: GinkgoT().TempDir()}, notifier: notifier()}
		frontend.StartAddonReminders()
		Expect(frontend.AddonReminderRunner()).To(BeNil())

		app.StartAddonReminders()
		DeferCleanup(app.stopAddonReminders)
		started := app.AddonReminderRunner()
		Expect(started).NotTo(BeNil())
		app.StartAddonReminders()
		Expect(app.AddonReminderRunner()).To(BeIdenticalTo(started))
		app.stopAddonReminders()
		app.stopAddonReminders()
	})

	It("keeps nothing of an incognito report in the wired store", func() {
		const secret = "SENTINEL-reminder-5e1f"
		found := func() []string {
			var places []string
			Expect(filepath.WalkDir(app.applicationConfig.DataPath, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				b, err := os.ReadFile(filepath.Clean(p))
				if strings.Contains(string(b), secret) {
					places = append(places, p)
				}
				return err
			})).To(Succeed())
			var tables []string
			Expect(app.authDB.Raw("SELECT name FROM sqlite_master WHERE type = 'table'").Scan(&tables).Error).To(Succeed())
			for _, table := range tables {
				var content []map[string]any
				Expect(app.authDB.Table(table).Find(&content).Error).To(Succeed())
				b, err := json.Marshal(content)
				Expect(err).NotTo(HaveOccurred())
				if strings.Contains(string(b), secret) {
					places = append(places, table)
				}
			}
			return places
		}
		Expect(report(privacy.ZeroRetention, "notes", key.ResourceID, contract.EventUpdated, "z", secret, "alice")).
			To(Equal(contract.RemindersSkipped))
		pass(due)
		Expect(rows("alice")).To(BeEmpty())
		Expect(found()).To(BeEmpty())
		// The same scan finds a report that may be kept.
		Expect(report(privacy.Normal, "notes", key.ResourceID, contract.EventUpdated, "n", secret, "alice")).To(BeEmpty())
		Expect(found()).NotTo(BeEmpty())
	})

	It("leaves a person for later when their features cannot be read", func() {
		note("a", "alice")
		Expect(app.authDB.Migrator().RenameTable("user_permissions", "user_permissions_away")).To(Succeed())
		// A broken table that GetUserPermissions cannot fill again.
		Expect(app.authDB.Exec("CREATE VIEW user_permissions AS SELECT * FROM no_such_table").Error).To(Succeed())
		_, err := runner.Host.Consent(ctx, "alice", "notes", "reminders")
		Expect(err).To(HaveOccurred())
		// A person with no account is refused, which is not a failure.
		allow("ghost", "notes")
		Expect(runner.Host.Consent(ctx, "ghost", "notes", "reminders")).To(Equal(reminders.Consent{Inbox: true}))
	})

	It("sends from a dedicated owner through the stored connection", func() {
		chats := &reminderChats{}
		DeferCleanup(UseConnectorTransportForTests(chats))
		app.applicationConfig.Addons.DedicatedOwner = true
		app.applicationConfig.SkipBindingCapsMigration = true
		bindings, err := connectors.NewJSON(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		app.studioConnStore = bindings
		chatStore, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		agentStore, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err := studio.New(studio.Deps{Store: chatStore, Agents: agentStore, Provider: provider.New(), Harness: studiotest.NewGateHarness(),
			StateDir: GinkgoT().TempDir(), Users: func(_ context.Context, id string) (*auth.User, error) { return &auth.User{ID: id}, nil }})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(svc.Close(ctx)).To(Succeed()) })
		var wired reminders.Store
		DeferCleanup(func(old func(*studio.ConnectorOptions)) { connectorOptionsForTests = old }, connectorOptionsForTests)
		connectorOptionsForTests = func(o *studio.ConnectorOptions) { wired = o.Reminders }
		app.startStudioConnectors(svc)
		Expect(app.studioConnectors).NotTo(BeNil())
		// The buttons are answered from the records that the runner writes.
		Expect(wired).NotTo(BeNil())
		Expect(wired).To(BeIdenticalTo(runner.Store))
		DeferCleanup(app.studioConnectors.Close)
		connect := func(user string) string {
			ag, err := svc.SaveAgent(ctx, user, agents.Agent{Name: "Helper", Model: "fake"})
			Expect(err).NotTo(HaveOccurred())
			info, err := app.studioConnectors.CreateConnector(ctx, user, studio.ConnectorInput{Kind: "chatty", Name: "Chat",
				AgentID: ag.ID, Token: "token-" + user, AcceptAny: true, Enabled: true, NotifyChat: "42"})
			Expect(err).NotTo(HaveOccurred())
			return info.ID
		}
		mine, theirs := connect("alice"), connect("bob")
		// A connection that is not the person's own never carries their
		// reminders, and one that carries another purpose none.
		allow("alice", "notes", delegations.Connection{Binding: mine}, delegations.Connection{Binding: theirs},
			delegations.Connection{Binding: "missing"})
		allow("bob", "notes", delegations.Connection{Binding: theirs, Purposes: []string{"summaries"}})
		note("a", "alice", "bob")
		pass(due)
		sent := chats.messages()
		Expect(sent).To(HaveLen(1))
		Expect(sent[0].Token).To(Equal("token-alice"))
		Expect(sent[0].Chat).To(Equal("42"))
		Expect(sent[0].Text).To(ContainSubstring("Title a"))
		// This platform has no buttons, so the host's words stand for them.
		Expect(sent[0].Text).To(HaveSuffix(`Reply "1h" to be reminded in 1 hour.`))

		chats.fail = true
		host := runner.Host
		err = host.Send(ctx, mine, "Title secret", nil, "")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).NotTo(ContainSubstring("secret"))
		err = host.Send(ctx, "missing", "Title secret", nil, "")
		Expect(errors.Is(err, studio.ErrBindingOff)).To(BeTrue())

		// The end of the context reaches the platform call.
		chats.fail, chats.hang = false, true
		bounded, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		began := time.Now()
		Expect(host.Send(bounded, mine, "Title", nil, "")).To(HaveOccurred())
		Expect(time.Since(began)).To(BeNumerically("<", 10*time.Second))

		// Without the connectors feature no chat is allowed.
		Expect(app.authDB.Model(&auth.UserPermission{}).Where("user_id = ?", "alice").
			Update("permissions", auth.PermissionMap{auth.FeatureAddons: true, auth.FeatureConnectors: false}).Error).To(Succeed())
		got, err := host.Consent(ctx, "alice", "notes", "reminders")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(reminders.Consent{Inbox: true}))
	})
})
