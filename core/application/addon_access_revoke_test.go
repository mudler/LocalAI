// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// revokeRecorder stands for the owner's revocation behind the gateway.
type revokeRecorder struct {
	mu    sync.Mutex
	asked map[string][]string
	fail  bool
	// check, when set, looks at the context of the call.
	check func(context.Context)
}

func (r *revokeRecorder) AccessRemoved(ctx context.Context, userID string, addons []string) error {
	if r.check != nil {
		r.check(ctx)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return errors.New("drain pending")
	}
	r.asked[userID] = append(r.asked[userID], addons...)
	return nil
}

var _ = Describe("saving a user's add-ons takes the removed ones away", func() {
	ctx := context.Background()
	var (
		db    *gorm.DB
		a     *Application
		rev   *revokeRecorder
		admin contract.Actor
		// switchedOff records the connector switch-offs, user/add-on.
		switchedOff []string
	)
	BeforeEach(func() {
		var err error
		db, err = auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		for id, role := range map[string]string{"root": auth.RoleAdmin, "bob": auth.RoleUser, "boss": auth.RoleAdmin} {
			Expect(db.Create(&auth.User{ID: id, Role: role, Status: auth.StatusActive}).Error).To(Succeed())
		}
		admin = contract.Actor{UserID: "root", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
		rev = &revokeRecorder{asked: map[string][]string{}}
		a = &Application{applicationConfig: &config.ApplicationConfig{Context: ctx}, authDB: db}
		a.addonGateway = &gateway.Gateway{
			Revalidate: auth.AddonRevalidate(db, auth.AddonModeNamedUser),
			HostSettingsAdmin: func(ctx context.Context, actor contract.Actor) error {
				return auth.ValidateAddonActor(ctx, db, actor, true)
			},
			AccessRevoker: rev,
		}
		a.installedAddons = func(context.Context) ([]string, error) { return []string{"a", "b", "c"}, nil }
		switchedOff = nil
		a.bindingsOff = func(_ context.Context, user, addon string) error {
			switchedOff = append(switchedOff, user+"/"+addon)
			return nil
		}
	})
	only := func(ids ...string) auth.AddonAllowlist { return auth.AddonAllowlist{Enabled: true, Addons: ids} }

	It("computes what All to Only took away from the installed add-ons", func() {
		warning, err := a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).To(BeEmpty())
		Expect(rev.asked["bob"]).To(ConsistOf("a", "c"))
		Expect(switchedOff).To(ConsistOf("bob/a", "bob/c"), "the connectors of the removed add-ons are switched off")
	})

	It("switches the connectors off even when the owner does not answer", func() {
		was := revokeTimeout
		revokeTimeout = 100 * time.Millisecond
		DeferCleanup(func() { revokeTimeout = was })
		var order []string
		rev.check = func(c context.Context) {
			order = append(order, "owner")
			<-c.Done() // the owner hangs until its bound
		}
		var offLive []bool
		a.bindingsOff = func(c context.Context, user, addon string) error {
			order = append(order, "connectors")
			offLive = append(offLive, c.Err() == nil)
			return nil
		}
		warning, err := a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		_ = warning
		Expect(offLive).To(Equal([]bool{true, true}), "each switch-off had time left")
		Expect(order).To(HaveLen(3))
		Expect(order[2]).To(Equal("owner"), "the connectors go off first")
	})

	It("warns when a connector cannot be switched off, and the access stands", func() {
		a.bindingsOff = func(context.Context, string, string) error { return errors.New("store down") }
		warning, err := a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).To(ContainSubstring("connectors"))
		Expect(rev.asked["bob"]).To(ConsistOf("a", "c"))
	})

	It("takes the add-ons away on a context of its own, which the end of the request does not cancel", func() {
		req, cancel := context.WithCancel(ctx)
		var during error
		var bounded bool
		rev.check = func(c context.Context) {
			cancel() // the administrator's request ends while the owner works
			during = c.Err()
			_, bounded = c.Deadline()
		}
		_, err := a.SaveUserAddons(req, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(during).NotTo(HaveOccurred())
		Expect(bounded).To(BeTrue(), "the revocation has a bound of its own")
		Expect(rev.asked["bob"]).To(ConsistOf("a", "c"))
	})

	It("takes away what left an Only list, and nothing when access grows", func() {
		_, err := a.SaveUserAddons(ctx, admin, "bob", only("a", "b"))
		Expect(err).NotTo(HaveOccurred())
		rev.asked = map[string][]string{}
		_, err = a.SaveUserAddons(ctx, admin, "bob", only("a"))
		Expect(err).NotTo(HaveOccurred())
		Expect(rev.asked["bob"]).To(Equal([]string{"b"}))
		rev.asked = map[string][]string{}
		_, err = a.SaveUserAddons(ctx, admin, "bob", auth.AddonAllowlist{})
		Expect(err).NotTo(HaveOccurred())
		Expect(rev.asked).To(BeEmpty())
	})

	It("stops nothing of an administrator, who keeps every add-on", func() {
		_, err := a.SaveUserAddons(ctx, admin, "boss", only())
		Expect(err).NotTo(HaveOccurred())
		Expect(rev.asked).To(BeEmpty())
	})

	It("keeps the saved access and warns when the revocation fails", func() {
		rev.fail = true
		warning, err := a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).To(ContainSubstring("running work"))
		got, err := auth.GetAddonAllowlist(db, "bob")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(only("b")))
	})

	It("warns when the installed add-ons cannot be read", func() {
		a.installedAddons = func(context.Context) ([]string, error) { return nil, errors.New("state unreadable") }
		warning, err := a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).NotTo(BeEmpty())
		got, err := auth.GetAddonAllowlist(db, "bob")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(only("b")))
	})

	It("asks the owner through the gateway where this process runs no add-on manager, and warns when it cannot answer", func() {
		// The gateway of the spec has neither a manager nor an owner to
		// forward to, so the owner's list cannot be read: that is a warning,
		// never "no add-on is installed".
		a.installedAddons = nil
		warning, err := a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).To(ContainSubstring("installed add-ons could not be read"))
		Expect(rev.asked).To(BeEmpty())
		a.addonGateway = nil
		warning, err = a.SaveUserAddons(ctx, admin, "bob", only())
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).To(BeEmpty(), "a process without add-ons has none to take away")
	})

	It("names the installed add-ons from the owner where this process runs no add-on manager", func() {
		// The gateway of the spec has neither a manager nor an owner to
		// forward to: the list of a frontend that cannot reach the owner is
		// unavailable, never "no add-on is installed", which would leave the
		// administrator's picker empty.
		Expect(a.InstalledAddonMeta(ctx, admin)).To(BeNil())
		a.addonGateway = nil
		Expect(a.InstalledAddonMeta(ctx, admin)).To(BeEmpty())
		Expect(a.InstalledAddonMeta(ctx, admin)).NotTo(BeNil(), "a process without add-ons has none installed")
	})

	It("refuses the revocation on the owner for a caller who is not an administrator", func() {
		warning, err := a.SaveUserAddons(ctx, contract.Actor{UserID: "bob", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}, "bob", only("b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(warning).NotTo(BeEmpty())
		Expect(rev.asked).To(BeEmpty())
	})

	It("fails, and stops nothing, when the change cannot be saved", func() {
		sql, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sql.Close()).To(Succeed())
		_, err = a.SaveUserAddons(ctx, admin, "bob", only("b"))
		Expect(err).To(HaveOccurred())
		Expect(rev.asked).To(BeEmpty())
	})
})

var _ = Describe("the owner's revocation of a user's add-ons", func() {
	ctx := context.Background()

	It("stops only the add-ons the store refuses now, and reports a store that cannot answer", func() {
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "bob", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		_, _, err = auth.UpdateAddonAllowlist(db, "bob", auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
		Expect(err).NotTo(HaveOccurred())
		var stopped []string
		r := addonAccessRevoker{db: db, stop: func(_ context.Context, user, addon string) error {
			stopped = append(stopped, user+"/"+addon)
			return nil
		}}
		// a was given back after the frontend asked: it is not stopped.
		Expect(r.AccessRemoved(ctx, "bob", []string{"a", "b"})).To(Succeed())
		Expect(stopped).To(Equal([]string{"bob/b"}))
		sql, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sql.Close()).To(Succeed())
		Expect(r.AccessRemoved(ctx, "bob", []string{"c"})).NotTo(Succeed())
		Expect(stopped).To(Equal([]string{"bob/b"}))
	})
})

var _ = Describe("stopping a user's work on one add-on on the owner", func() {
	ctx := context.Background()
	bob := contract.Actor{UserID: "bob", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
	ok := func(context.Context, contract.Actor) error { return nil }
	var (
		a  *Application
		in *hostops.InFlight
	)
	build := func(drain time.Duration) {
		store, err := policy.OpenStore(filepath.Join(GinkgoT().TempDir(), "policy"), policy.ModeNamedUser)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		in = hostops.NewInFlight()
		a = &Application{applicationConfig: &config.ApplicationConfig{Context: ctx}}
		a.addonPolicy = policy.New(store, policy.Options{Revalidate: ok, DrainTimeout: drain})
		a.addonHostOps = &addonruntime.HostOps{InFlight: in}
	}
	// lateLease starts a run admitted before the save that, once cancelled,
	// still makes a request and leases a job for it, then waits for stay.
	lateLease := func(stay <-chan struct{}) <-chan struct{} {
		started := make(chan struct{})
		go func() {
			_ = a.addonPolicy.AdmitAddon(ctx, bob, "a", func(run context.Context) error {
				close(started)
				<-run.Done()
				env := contract.Envelope{
					Request:   contract.Request{AddonID: "a", OperationID: "late", Generation: 1, Action: "act"},
					Authority: contract.Authority{Actor: bob, Scope: "act", ExpiresAt: time.Now().Add(time.Minute)},
				}
				end := in.BeginRuntime(env, hostops.Binding{}, false, "inc1")
				_ = in.Lease("a", "late", "inc1", "job-late", time.Now().Add(time.Hour))
				end()
				<-stay
				return nil
			})
		}()
		return started
	}

	It("ends a lease that the cancelled work made while it stopped", func() {
		build(2 * time.Second)
		stay := make(chan struct{})
		close(stay)
		Eventually(lateLease(stay)).Should(BeClosed())
		Expect(a.stopUserAddon(ctx, "bob", "a")).To(Succeed())
		Expect(in.Leases("a")).To(BeZero())
	})

	It("ends that lease also when the work does not stop in the bound", func() {
		build(100 * time.Millisecond)
		stay := make(chan struct{})
		defer close(stay)
		Eventually(lateLease(stay)).Should(BeClosed())
		Expect(a.stopUserAddon(ctx, "bob", "a")).To(MatchError(policy.ErrDrainPending))
		Expect(in.Leases("a")).To(BeZero())
	})
})
