// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("System operations", func() {
	const op, addon = "system.test", "fixture-distro"

	var (
		f     *fixture
		auth  *liveAuthority
		calls []Call
	)
	handler := func(_ context.Context, c Call) (json.RawMessage, error) {
		calls = append(calls, c)
		return json.RawMessage(fmt.Sprintf(`{"n":%d}`, len(calls))), nil
	}
	serve := func() {
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "")
	}
	// record puts a request in flight the way the runtime client does, from
	// the context the host called the add-on with.
	record := func(ctx context.Context, operationID string, actor contract.Actor, expires time.Duration) func() {
		e := env(addon, operationID, "read", time.Now().Add(expires))
		e.Authority.Actor = actor
		end := f.inflight.BeginCall(ctx, e, "")
		DeferCleanup(end)
		return end
	}
	// begin is a request that a person made on an add-on page.
	begin := func(operationID string, actor contract.Actor, expires time.Duration) func() {
		return record(WithPageCall(context.Background()), operationID, actor, expires)
	}
	chat := Binding{ChatID: "chat1", Principal: "p1"}
	root := contract.Actor{UserID: "root", CredentialID: "session:s1", Mode: "named-user"}
	user := contract.Actor{UserID: "u1", CredentialID: "session:s2", Mode: "named-user"}
	code := func(operationID, name string) (int, string) {
		status, out := f.call("secret", operationID, name, `{}`)
		if out.Error == nil {
			return status, ""
		}
		return status, out.Error.Code
	}

	BeforeEach(func() {
		calls = nil
		// No user holds any feature: a System operation must not ask.
		f = newFixture(func(string, string) bool { return false })
		f.b.SetSystemAdminCheck(func(a contract.Actor) bool { return a.UserID == "root" })
		Expect(f.b.Register(Spec{Op: op, Scope: "read", System: true, NodeBound: true, Handler: handler})).To(Succeed())
		auth = &liveAuthority{grants: map[string]Reason{op: ReasonNone, "finetune.get": ReasonNone}}
		serve()
	})

	It("registers only under a privileged name, never as inbound", func() {
		Expect(f.b.Register(Spec{Op: "finetune.other", Scope: "read", Feature: "fine_tuning", System: true, Handler: handler})).
			To(MatchError(ContainSubstring("privileged")))
		Expect(f.b.Register(Spec{Op: "system.inbound", Scope: ScopeInbound, System: true, Handler: handler})).ToNot(Succeed())
		Expect(f.b.Ops()).ToNot(ContainElements("finetune.other", "system.inbound"))
	})

	It("runs a background call with no actor and nothing of a user", func() {
		status, _ := code("made-up", op)
		Expect(status).To(Equal(http.StatusOK))
		Expect(calls).To(HaveLen(1))
		c := calls[0]
		Expect(c.Arguments).To(MatchJSON(`{}`))
		c.Arguments = nil
		Expect(c).To(Equal(Call{AddonID: addon, OperationID: "made-up"}))
	})

	It("refuses a background call without a grant as an unknown operation", func() {
		for _, why := range []Reason{ReasonNotGranted, ReasonDeniedByAdmin, ReasonIdentityMismatch} {
			auth.set(op, why)
			status, c := code("made-up", op)
			Expect(status).To(Equal(http.StatusForbidden))
			Expect(c).To(Equal("unknown_op"))
		}
		Expect(calls).To(BeEmpty())
	})

	It("still needs a live request for any other operation", func() {
		status, c := code("made-up", "finetune.get")
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(c).To(Equal("no_live_operation"))
	})

	It("still checks the incarnation credential", func() {
		status, _ := f.call("nope", "made-up", op, `{}`)
		Expect(status).To(Equal(http.StatusUnauthorized))
		Expect(calls).To(BeEmpty())
	})

	It("refuses a background operation ID that is too long to remember", func() {
		status, c := code(strings.Repeat("x", 257), op)
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(c).To(Equal("bad_request"))
	})

	It("runs for an administrator who holds no feature", func() {
		begin("op1", root, time.Minute)
		status, _ := code("op1", op)
		Expect(status).To(Equal(http.StatusOK))
		Expect(calls[0].Actor).To(Equal(root))
	})

	// A model can be talked into a call, so only a page request counts.
	DescribeTable("refuses a live call that no add-on page made",
		func(ctx context.Context, actor contract.Actor) {
			f.b.SetSystemAdminCheck(func(contract.Actor) bool { return true })
			record(ctx, "op1", actor, time.Minute)
			status, c := code("op1", op)
			Expect(status).To(Equal(http.StatusForbidden))
			Expect(c).To(Equal("feature"))
			Expect(calls).To(BeEmpty())
		},
		Entry("an administrator's request bound to a chat", WithBinding(context.Background(), chat), root),
		Entry("a page request bound to a chat", WithPageCall(WithBinding(context.Background(), chat)), root),
		Entry("a chat turn of the local owner", WithBinding(context.Background(), chat),
			contract.Actor{UserID: "local-owner", CredentialID: "local-owner", Mode: "local-owner"}),
		Entry("an unattended run, bound to no chat", context.Background(),
			contract.Actor{UserID: "local-owner", CredentialID: "local-owner", Mode: "local-owner"}),
		Entry("a chat completion of an administrator's browser", context.Background(), root),
	)

	// The apply of a chat's write tool reaches some act operations below their
	// scope. It must never reach a System operation, even with a page mark.
	It("refuses the apply of a chat's write tool, with or without a page mark", func() {
		f.b.SetSystemAdminCheck(func(contract.Actor) bool { return true })
		const apply = "system.apply"
		Expect(f.b.Register(Spec{Op: apply, Scope: "apply", System: true, Handler: handler})).To(Succeed())
		auth.set(apply, ReasonNone)
		for i, ctx := range []context.Context{
			WithChatFiles(WithBinding(context.Background(), chat)),
			WithPageCall(WithChatFiles(WithBinding(context.Background(), chat))),
		} {
			id := fmt.Sprintf("files%d", i)
			e := env(addon, id, "apply", time.Now().Add(time.Minute))
			e.Authority.Actor = root
			DeferCleanup(f.inflight.BeginCall(ctx, e, ""))
			status, c := code(id, apply)
			Expect(status).To(Equal(http.StatusForbidden), id)
			Expect(c).To(Equal("feature"), id)
		}
		Expect(calls).To(BeEmpty())
	})

	It("refuses an operation ID that a page and another path share", func() {
		begin("op1", root, time.Minute)
		record(context.Background(), "op1", root, time.Minute)
		_, c := code("op1", op)
		Expect(c).To(Equal("no_live_operation"))
		Expect(calls).To(BeEmpty())
	})

	It("refuses a live call of a person who is not an administrator", func() {
		begin("op1", user, time.Minute)
		status, c := code("op1", op)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(c).To(Equal("feature"))
		Expect(calls).To(BeEmpty())
	})

	It("does not trust the local-owner mode by itself", func() {
		begin("op1", contract.Actor{UserID: "u1", CredentialID: "x", Mode: "local-owner"}, time.Minute)
		_, c := code("op1", op)
		Expect(c).To(Equal("feature"))
	})

	It("refuses every live call without a System administrator check", func() {
		f.b.SetSystemAdminCheck(nil)
		f.b.SetAdminCheck(func(contract.Actor) bool { return true })
		begin("op1", root, time.Minute)
		_, c := code("op1", op)
		Expect(c).To(Equal("feature"))
		Expect(calls).To(BeEmpty())
	})

	It("keeps the scope rule for a live call", func() {
		Expect(f.b.Register(Spec{Op: "system.apply", Scope: "apply", System: true, Handler: handler})).To(Succeed())
		auth.set("system.apply", ReasonNone)
		begin("op1", root, time.Minute)
		_, c := code("op1", "system.apply")
		Expect(c).To(Equal("scope"))
	})

	It("refuses a paired client, even of an administrator and listed for clients", func() {
		ClientCallOps[op] = true
		DeferCleanup(func() { delete(ClientCallOps, op) })
		begin("op1", contract.Actor{UserID: "root", CredentialID: contract.ClientCredentialPrefix + "k1", Mode: "named-user"}, time.Minute)
		status, c := code("op1", op)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(c).To(Equal("unknown_op"))
		Expect(calls).To(BeEmpty())
	})

	It("refuses a job lease, even for an operation listed for leases", func() {
		LeaseOps[op] = true
		DeferCleanup(func() { delete(LeaseOps, op) })
		end := f.inflight.BeginRuntime(env(addon, "op1", "read", time.Now().Add(time.Minute)), Binding{}, false, "inc")
		Expect(f.inflight.Lease(addon, "op1", "inc", "job1", time.Now().Add(time.Minute))).To(Succeed())
		end()
		f.h = f.b.HandlerForRuntime(addon, "secret", auth, 1, "inc")
		status, c := code("op1", op)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(c).To(Equal("scope"))
		Expect(calls).To(BeEmpty())
	})

	// A request the host still holds is never read as "no request".
	It("refuses an expired request instead of running it in the background", func() {
		begin("op1", user, -time.Second)
		status, c := code("op1", op)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(c).To(Equal("no_live_operation"))
		Expect(calls).To(BeEmpty())
	})

	It("refuses an operation ID that two requests share with different actors", func() {
		begin("op1", user, time.Minute)
		begin("op1", root, time.Minute)
		_, c := code("op1", op)
		Expect(c).To(Equal("no_live_operation"))
		Expect(calls).To(BeEmpty())
	})

	// The host cannot know an ID that ended or that the add-on invented: the
	// grant alone allows the call, so it must carry nothing of the request.
	It("runs a finished request as a background call with nothing of it", func() {
		record(WithBinding(context.Background(), chat), "op1", user, time.Minute)()
		status, _ := code("op1", op)
		Expect(status).To(Equal(http.StatusOK))
		Expect(calls[0].Actor).To(Equal(contract.Actor{}))
		Expect(calls[0].ChatID + calls[0].ChatPrincipal + calls[0].ResourceID + calls[0].Scope).To(BeEmpty())
	})

	Context("idempotent operations", func() {
		const idem = "system.once"
		BeforeEach(func() {
			Expect(f.b.Register(Spec{Op: idem, Scope: "read", System: true, Idempotent: true, Handler: handler})).To(Succeed())
			Expect(f.b.Register(Spec{Op: "finetune.once", Scope: "read", Feature: "fine_tuning", Idempotent: true, Handler: handler})).To(Succeed())
			auth.set(idem, ReasonNone)
		})
		result := func(operationID string) string {
			status, out := f.call("secret", operationID, idem, `{}`)
			Expect(status).To(Equal(http.StatusOK))
			return string(out.Result)
		}

		It("never shares a result between a person and the background", func() {
			end := begin("op1", root, time.Minute)
			Expect(result("op1")).To(Equal(`{"n":1}`))
			end()
			Expect(result("op1")).To(Equal(`{"n":2}`))
			Expect(result("op1")).To(Equal(`{"n":2}`))
			begin("op1", root, time.Minute)
			Expect(result("op1")).To(Equal(`{"n":1}`))
		})

		// The add-on picks background IDs, so they must not use up the places
		// of the other operations.
		It("bounds what background IDs can make the host remember", func() {
			for i := range idempotentEntries + 1 {
				result(fmt.Sprintf("bg%d", i))
			}
			Expect(len(f.b.background)).To(Equal(backgroundPerAddon))
			Expect(f.b.done).To(BeEmpty())
		})
	})

	It("refuses clearly where System operations are off", func() {
		f.b.DisableSystem("not available in distributed mode")
		for _, live := range []bool{false, true} {
			if live {
				begin("op1", root, time.Minute)
			}
			status, out := f.call("secret", "op1", op, `{}`)
			Expect(status).To(Equal(http.StatusConflict))
			Expect(out.Error.Code).To(Equal("conflict"))
			Expect(out.Error.Message).To(Equal("not available in distributed mode"))
		}
		Expect(calls).To(BeEmpty())
		auth.set(op, ReasonNotGranted)
		_, c := code("op1", op)
		Expect(c).To(Equal("unknown_op"), "an add-on without the grant learns nothing")
	})

	Context("when the host refuses node-bound operations", func() {
		nodeBound := []string{OpSystemInfo, OpModelsRecommend, OpModelsInstall, OpModelsStatus,
			OpBackendsList, OpBackendsInstall, OpBackendsUpgrade, OpBackendsStatus,
			OpUpdateSettingsGet, OpUpdateSettingsSet}
		portable := []string{OpCredentialsStatus, OpCredentialsSet, OpCredentialsDelete,
			OpBrandingSet, OpBrandingClear, OpSetupComplete, OpSetupReopen}
		const msg = "this operation works on a single node only"

		registerAll := func(b *Broker) {
			jobs := NewInstanceJobs()
			Expect(RegisterSystemInfo(b, nil)).To(Succeed())
			Expect(RegisterModels(b, nil, nil, jobs)).To(Succeed())
			Expect(RegisterBackends(b, nil, nil, jobs)).To(Succeed())
			Expect(RegisterUpdateSettings(b, nil, nil)).To(Succeed())
			Expect(RegisterCredentials(b, nil, nil)).To(Succeed())
			Expect(RegisterBranding(b, nil, nil)).To(Succeed())
			Expect(RegisterSetup(b, nil, nil)).To(Succeed())
		}

		It("decides NodeBound explicitly for every System operation", func() {
			b := newFixture(func(string, string) bool { return false }).b
			registerAll(b)
			b.mu.Lock()
			defer b.mu.Unlock()
			seen := 0
			for name, spec := range b.specs {
				if !spec.System {
					continue
				}
				seen++
				switch {
				case slices.Contains(nodeBound, name):
					Expect(spec.NodeBound).To(BeTrue(), name)
				case slices.Contains(portable, name):
					Expect(spec.NodeBound).To(BeFalse(), name)
				default:
					Fail("System operation " + name + " has no NodeBound decision")
				}
			}
			Expect(seen).To(Equal(len(nodeBound) + len(portable)))
		})

		It("refuses node-bound operations and runs the others", func() {
			registerAll(f.b)
			f.b.DisableSystem(msg)
			for _, name := range append(slices.Clone(nodeBound), portable...) {
				auth.set(name, ReasonNone)
			}
			for _, name := range nodeBound {
				status, out := f.call("secret", "n-"+name, name, `{}`)
				Expect(status).To(Equal(http.StatusConflict), name)
				Expect(out.Error.Code).To(Equal("conflict"), name)
			}
			for _, name := range portable {
				status, _ := f.call("secret", "p-"+name, name, `{}`)
				Expect(status).ToNot(Equal(http.StatusConflict), name)
			}
		})

		It("reports the refusal per operation", func() {
			registerAll(f.b)
			Expect(f.b.OperationRefusal(OpModelsInstall)).To(BeEmpty())
			f.b.DisableSystem(msg)
			Expect(f.b.OperationRefusal(OpModelsInstall)).To(Equal(msg))
			Expect(f.b.OperationRefusal(OpCredentialsSet)).To(BeEmpty())
			Expect(f.b.OperationRefusal("no.such.op")).To(BeEmpty())
		})
	})
})
