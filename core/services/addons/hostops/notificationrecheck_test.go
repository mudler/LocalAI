// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"errors"
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The answer to a message is checked again when it arrives. These tests send
// a question by purpose and resource over a default connection, then change
// what the check reads, one thing at a time.
var _ = Describe("rechecking the grant of a question when it is answered", func() {
	var (
		f   *delegatedFixture
		act delegations.Action
	)
	ctx := context.Background()
	BeforeEach(func() {
		f = newDelegatedFixture()
		f.host.MayUse = func(context.Context, string, string) error { return nil }
		f.host.ResourceAllowed = func(string, string, string) bool { return true }
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Helper", Purposes: []string{"questions"}, FeatureLevel: contract.AgentScopeFeatureLevel}, addonID == "notes", nil
		}
		f.host.Agents = &scoped{limits: map[string]*contract.AgentLimit{"ag": limitOf("r1", "read")}}
		b := f.bindings["b-ann"]
		b.AgentID = "ag"
		f.bindings["b-ann"] = b
		id := f.delegate("ann", "notes", "b-ann", "")
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Pause it?", "purpose": "questions", "resourceId": "r1",
			"actions": []map[string]string{{"id": "pause", "label": "Pause it"}}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts).To(HaveLen(1))
		var ok bool
		var err error
		act, ok, err = f.store.ActionByToken(ctx, strings.TrimPrefix(f.posts[0].Actions[0].ID, contract.DelegatedActionsPrefix))
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(act.Route).NotTo(BeNil())
	})

	It("lets a fresh question be answered", func() {
		Expect(f.host.NotificationAllowed(ctx, act)).To(BeTrue())
		Expect(f.host.NotificationRefusal(ctx, act)).To(BeNil())
	})

	DescribeTable("says which check failed",
		func(change func(), reason error, transient bool) {
			change()
			Expect(f.host.NotificationAllowed(ctx, act)).To(BeFalse())
			err := f.host.NotificationRefusal(ctx, act)
			Expect(err).To(MatchError(reason))
			Expect(errors.Is(err, ErrNotificationUnverified)).To(Equal(transient))
		},
		Entry("the limit of the agent cannot be read", func() { f.host.Agents = failingScoper{scopingRunner{&fakeRunner{}, nil}} }, ErrNotificationUnverified, true),
		Entry("the add-on list cannot be read", func() {
			f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
				return AddonFacts{}, false, errors.New("timeout")
			}
		}, ErrNotificationUnverified, true),
		Entry("the add-on is not in the list", func() {
			f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) { return AddonFacts{}, false, nil }
		}, ErrNotificationAddonOff, false),
		Entry("the add-on dropped the purpose", func() {
			f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
				return AddonFacts{Purposes: []string{"results"}, FeatureLevel: contract.AgentScopeFeatureLevel}, true, nil
			}
		}, ErrNotificationPurpose, false),
		Entry("the owner may no longer use the add-on", func() {
			f.host.MayUse = func(context.Context, string, string) error { return errors.New("off") }
		}, ErrNotificationOwner, false),
		Entry("the resource is no longer allowed", func() { f.host.ResourceAllowed = func(string, string, string) bool { return false } }, ErrNotificationResource, false),
		Entry("the connection is turned off", func() {
			b := f.bindings["b-ann"]
			b.Enabled = false
			f.bindings["b-ann"] = b
		}, ErrNotificationRoute, false),
		Entry("the delegation is gone", func() {
			err := f.store.Delete(ctx, "ann", "notes")
			Expect(err).NotTo(HaveOccurred())
		}, ErrNotificationDelegation, false),
	)
})
