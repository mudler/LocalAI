// SPDX-License-Identifier: MIT
package preinstall_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	endpoints "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/preinstall"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// watchedHost is the manager as recovery reaches it, with a process that
// recovery believes is running and a record of how each hold ended.
type watchedHost struct {
	recovery.UpgradeHost
	running           bool
	resumed, released int
}

func (h *watchedHost) Info(ctx context.Context, id string) (recovery.Info, error) {
	info, err := h.UpgradeHost.Info(ctx, id)
	info.Running = h.running
	return info, err
}

func (h *watchedHost) Quiesce(ctx context.Context, id string) (recovery.Quiesced, error) {
	q, err := h.UpgradeHost.Quiesce(ctx, id)
	if err != nil {
		return nil, err
	}
	return &watchedHold{q, h}, nil
}

type watchedHold struct {
	recovery.Quiesced
	h *watchedHost
}

func (q *watchedHold) Resume(ctx context.Context) error {
	q.h.resumed++
	return q.Quiesced.Resume(ctx)
}

func (q *watchedHold) Release() {
	q.h.released++
	q.Quiesced.Release()
}

// failingPolicy fails a restore after the add-on was stopped for it.
type failingPolicy struct{ fakePolicy }

func (failingPolicy) LostWrites(context.Context, string, time.Time) (int, error) {
	return 0, errors.New("no ledger")
}

var _ = Describe("recovery and routes of a required add-on", func() {
	var r *rig
	BeforeEach(func() { r = newRig() })

	boot := func(required bool) config.AddonPreinstall {
		GinkgoHelper()
		p := r.file(r.bundleFile(seed{version: "1.2.3"}), "")
		p.Addons[0].Required = required
		r.deployment = p
		r.restart()
		Expect(preinstall.Apply(ctx, r.manager, p)).To(BeEmpty())
		return p
	}
	// watched is a recovery over the same folders whose process is running.
	watched := func(policy recovery.PolicyPort) (*recovery.Recovery, *watchedHost) {
		GinkgoHelper()
		host := &watchedHost{UpgradeHost: r.manager.RecoveryHost(), running: true}
		rec, err := recovery.New(recovery.Config{Root: filepath.Join(r.dir, "owner"), Host: host, Policy: policy,
			Admin: func(context.Context, contract.Actor) error { return nil }})
		Expect(err).NotTo(HaveOccurred())
		return rec, host
	}
	plain := func() fakePolicy { return fakePolicy{export: func() {}} }
	needsRecovery := func() {
		GinkgoHelper()
		dir := filepath.Join(r.dir, "owner", "recovery", addonID)
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"state":"needs-recovery"}`), 0o600)).To(Succeed())
	}

	It("restores a running required add-on and starts it again", func() {
		boot(true)
		r.keepData()
		rec, host := watched(plain())
		backup, err := rec.Backup(ctx, addonID)
		Expect(err).NotTo(HaveOccurred())
		host.resumed, host.released = 0, 0
		Expect(rec.Restore(ctx, admin, backup.ID, nil)).To(Succeed())
		Expect(host.resumed).To(Equal(1))
		Expect(host.released).To(BeZero())
		Expect(r.status().DesiredEnabled).To(BeTrue())
		_, err = r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: "off", AddonID: addonID, Action: "disable"})
		Expect(err).To(MatchError(addons.ErrOperationFailed))
	})

	It("starts a required add-on again when its restore fails", func() {
		boot(true)
		r.keepData()
		rec, host := watched(failingPolicy{plain()})
		backup, err := rec.Backup(ctx, addonID)
		Expect(err).NotTo(HaveOccurred())
		host.resumed, host.released = 0, 0
		Expect(rec.Restore(ctx, admin, backup.ID, nil)).To(MatchError(ContainSubstring("no ledger")))
		Expect(host.resumed).To(Equal(1))
		Expect(host.released).To(BeZero())
	})

	It("still asks for an add-on that is not required to be stopped first", func() {
		boot(false)
		r.keepData()
		rec, _ := watched(plain())
		backup, err := rec.Backup(ctx, addonID)
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Restore(ctx, admin, backup.ID, nil)).To(MatchError(recovery.ErrAddonRunning))
	})

	It("purges only the data, and only while the data needs recovery", func() {
		boot(true)
		r.keepData()
		rec, host := watched(plain())
		host.running = false
		purge := func(s recovery.PurgeScope) error {
			_, err := rec.Purge(ctx, admin, addonID, s, addonID)
			return err
		}
		Expect(purge(recovery.PurgeScope{Data: true})).To(MatchError(recovery.ErrRequired))
		needsRecovery()
		Expect(purge(recovery.PurgeScope{Data: true, Backups: true})).To(MatchError(recovery.ErrRequired))
		Expect(purge(recovery.PurgeScope{Data: true, RecoveryCopies: true})).To(MatchError(recovery.ErrRequired))
		Expect(purge(recovery.PurgeScope{Backups: true})).To(MatchError(recovery.ErrRequired))
		Expect(purge(recovery.PurgeScope{Data: true})).To(Succeed())
		Expect(rec.StateOf(addonID)).To(Equal("ready"))
		Expect(host.resumed).To(Equal(1))
		s := r.status()
		Expect(s.Installed).To(BeTrue())
		Expect(s.DesiredEnabled).To(BeTrue())
		Expect(purge(recovery.PurgeScope{Data: true})).To(MatchError(recovery.ErrRequired))
	})

	Describe("the official library", func() {
		release := func(v string) string {
			return "https://github.com/mudler/LocalAI/releases/download/" + v + "/addons-index.yaml"
		}
		// official is a start of a LocalAI whose official library is at url.
		official := func(url, bundle string) []preinstall.Failure {
			GinkgoHelper()
			_, err := r.sources.SeedDefaults(catalog.Source{ID: catalog.OfficialLibraryID, Name: "Official", URL: url, Enabled: true,
				Policy: catalog.VerificationPolicy{RequireSignature: true, Issuer: issuer, Identity: signer}})
			Expect(err).NotTo(HaveOccurred())
			p := r.file(bundle, "")
			p.Addons[0].Required = true
			p.Addons[0].Library.ID, p.Addons[0].Library.URL = catalog.OfficialLibraryID, url
			r.deployment = p
			r.restart()
			return preinstall.Apply(ctx, r.manager, p)
		}
		bundleOf := func(version, url string) string {
			return r.bundleFile(seed{version: version, library: catalog.OfficialLibraryID, url: url})
		}
		protected := func(op string) {
			GinkgoHelper()
			st, err := r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: op, AddonID: addonID, Action: "uninstall"})
			Expect(err).To(MatchError(addons.ErrOperationFailed))
			Expect(st.FailureCode).To(Equal(addons.CauseRequiredByDeployment))
		}

		It("protects its add-on, also across a LocalAI upgrade", func() {
			Expect(official(release("v1.0.0"), bundleOf("1.2.3", release("v1.0.0")))).To(BeEmpty())
			Expect(r.status().Generations[0].Receipt.Signer).To(BeEmpty())
			protected("a")
			// The new LocalAI names another index; the old install is still held.
			Expect(official(release("v1.1.0"), filepath.Join(r.dir, "missing.zip"))).NotTo(BeEmpty())
			protected("b")
			Expect(official(release("v1.1.0"), bundleOf("1.3.0", release("v1.1.0")))).To(BeEmpty())
			Expect(r.version()).To(Equal("1.3.0"))
			protected("c")
		})
	})

	Describe("through the HTTP routes", func() {
		// stop calls the apps stop route of a server that serves g.
		stop := func(g *gateway.Gateway) (int, map[string]any) {
			GinkgoHelper()
			app := echo.New()
			app.POST("/api/addons/apps/:id/stop", endpoints.StopApp(g, nil, endpoints.WithOwnership(auth.AddonModeLocalOwner)))
			req := httptest.NewRequest(http.MethodPost, "/api/addons/apps/"+addonID+"/stop", strings.NewReader(`{"operationId":"stop-1","generation":1}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			app.ServeHTTP(w, req)
			var body struct {
				Error map[string]any `json:"error"`
			}
			Expect(json.Unmarshal(w.Body.Bytes(), &body)).To(Succeed(), w.Body.String())
			return w.Code, body.Error
		}
		allow := func(context.Context, contract.Actor) error { return nil }
		owner := func() *gateway.Gateway { return &gateway.Gateway{Manager: r.manager, Revalidate: allow} }
		// frontend forwards to a real owner over the carrier.
		frontend := func() *gateway.Gateway {
			GinkgoHelper()
			keys := filepath.Join(GinkgoT().TempDir(), "keys")
			Expect(gateway.GenerateCarrierKeys(keys, []string{"127.0.0.1"})).To(Succeed())
			server := httptest.NewUnstartedServer(nil)
			address := "https://" + server.Listener.Addr().String()
			carrier := func(role string) *gateway.Carrier {
				cfg, err := gateway.LoadCarrierConfig(keys, role, address)
				Expect(err).NotTo(HaveOccurred())
				c, err := gateway.NewCarrier(*cfg)
				Expect(err).NotTo(HaveOccurred())
				return c
			}
			o := carrier("owner")
			handler, err := o.OwnerHandler(owner())
			Expect(err).NotTo(HaveOccurred())
			server.Config.Handler, server.TLS = handler, o.ServerTLS()
			server.StartTLS()
			DeferCleanup(server.Close)
			return &gateway.Gateway{Forward: carrier("frontend"), Revalidate: allow}
		}

		DescribeTable("answers a stop with 403 and says why",
			func(g func() *gateway.Gateway) {
				boot(true)
				code, body := stop(g())
				Expect(code).To(Equal(http.StatusForbidden))
				Expect(body["type"]).To(Equal("required_by_deployment"))
				Expect(body["message"]).To(ContainSubstring("This deployment requires the add-on"))
			},
			Entry("on the owner", func() *gateway.Gateway { return owner() }),
			Entry("from a frontend, over the carrier", func() *gateway.Gateway { return frontend() }),
		)

		It("types a refused purge as a 409", func() {
			boot(true)
			args, err := json.Marshal(map[string]any{"scope": map[string]bool{"data": true}, "confirm": addonID})
			Expect(err).NotTo(HaveOccurred())
			out, err := owner().Dispatch(ctx, admin, contract.Request{OperationID: "purge-1", AddonID: addonID, Action: gateway.ActionRecoveryPurge, Arguments: args})
			Expect(err).NotTo(HaveOccurred())
			var env gateway.RecoveryEnvelope
			Expect(json.Unmarshal(out.Payload, &env)).To(Succeed())
			Expect(env.Error).NotTo(BeNil())
			Expect(env.Error.Type).To(Equal("required_by_deployment"))
			Expect(env.Error.Status).To(Equal(http.StatusConflict))
		})
	})
})
