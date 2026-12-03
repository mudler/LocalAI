//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The whole way of a privileged operation: the real grant store and authority,
// scoped to a package as the supervisor does it, in front of the broker. The
// operation exists in this test only.
var _ = Describe("a privileged System operation through the broker", func() {
	const id, op = "fixture-distro", "system.test"

	signed := func(signer string) packages.PackageReceipt {
		r := packages.PackageReceipt{SourceID: "distro", SourceURL: "oci://registry.invalid/library", Verification: "sha256+sigstore", Digest: "sha256:abc",
			Policy: &catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.invalid", Identity: signer}}
		r.Manifest.ID = id
		return r
	}
	var (
		store  *hostgrants.Store
		broker *hostops.Broker
	)
	BeforeEach(func() {
		var err error
		store, err = hostgrants.Open(filepath.Join(GinkgoT().TempDir(), "policy", "host-grants.json"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = store.Close() })
		broker = hostops.New(hostops.NewInFlight(), nil, contract.DefaultLimits())
		Expect(broker.Register(hostops.Spec{Op: op, Scope: "read", System: true, Handler: func(context.Context, hostops.Call) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		}})).To(Succeed())
	})

	authority := func(floor hostgrants.Floor) hostops.Authority {
		return hostgrants.NewAuthority(hostgrants.AuthorityConfig{Floor: floor, Store: store, Context: func(string) hostgrants.Context {
			return hostgrants.Context{Identity: "disk:" + id, Completed: func(string) bool { return true }}
		}})
	}
	deployment := func(deny ...string) hostgrants.Floor {
		return hostgrants.Floor{Grants: map[string][]string{id: {"system."}}, Deny: map[string][]string{id: deny},
			Bound: map[string]string{id: signed("a").LibraryIdentity()}}
	}
	// approve stores what an administrator approves at install.
	approve := func(r packages.PackageReceipt) {
		_, err := store.Update(ctx, hostgrants.Patch{Addons: map[string]*hostgrants.AddonGrants{id: {
			Identity: "disk:" + id, Generation: 1, OperationID: "op-1",
			Ops: []hostgrants.OpGrant{{Name: op, Source: hostgrants.SourceInstall, Key: r.GrantKey()}},
		}}}, 0, "approve")
		Expect(err).NotTo(HaveOccurred())
	}
	call := func(auth hostops.Authority, r packages.PackageReceipt) int {
		h := broker.HandlerForRuntime(id, "secret", hostops.ForPackage(auth, r.HostPackage()), 1, "inc")
		body, err := json.Marshal(contract.HostRequest{OperationID: "background", Op: op})
		Expect(err).NotTo(HaveOccurred())
		req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
		req.Header.Set(contract.HostCredentialHeader, "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	It("serves the package the deployment names and no other", func() {
		auth := authority(deployment())
		Expect(call(auth, signed("a"))).To(Equal(http.StatusOK))
		Expect(call(auth, signed("b"))).To(Equal(http.StatusForbidden))
		Expect(call(auth, packages.PackageReceipt{})).To(Equal(http.StatusForbidden))
	})

	It("serves the package a person approved and no other", func() {
		approve(signed("a"))
		auth := authority(hostgrants.Floor{})
		Expect(call(auth, signed("a"))).To(Equal(http.StatusOK))
		Expect(call(auth, signed("b"))).To(Equal(http.StatusForbidden))
	})

	It("lets a deny rule win over both grants", func() {
		approve(signed("a"))
		Expect(call(authority(deployment(op)), signed("a"))).To(Equal(http.StatusForbidden))
		deny := map[string][]string{"*": {"system."}}
		auth := authority(deployment())
		Expect(call(auth, signed("a"))).To(Equal(http.StatusOK))
		_, err := store.Update(ctx, hostgrants.Patch{Deny: &deny}, store.View().Revision, "deny")
		Expect(err).NotTo(HaveOccurred())
		Expect(call(auth, signed("a"))).To(Equal(http.StatusForbidden), "a deny applies to the next call")
	})

	It("holds an unreviewed replacement from another signer", func() {
		approve(signed("a"))
		m := newUpdateRig(false).m
		Expect(newGrantSim(m)).NotTo(BeNil())
		m.authority.Store(nil)
		m.SetAuthority(authority(hostgrants.Floor{}))
		m.journal.Addons[id] = Status{Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: signed("a")}}}
		upgrade := LifecycleCommand{Action: "upgrade", AddonID: id}
		_, _, err := m.approvedGrant(ctx, upgrade, signed("b"))
		var refusal *HostRequirementsRefusal
		Expect(errors.As(err, &refusal)).To(BeTrue(), "got %v", err)
		Expect(refusal.SourceChanged).To(BeTrue())
		_, _, err = m.approvedGrant(ctx, upgrade, signed("a"))
		Expect(err).NotTo(HaveOccurred())
	})
})
