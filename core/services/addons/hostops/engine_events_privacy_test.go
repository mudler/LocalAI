package hostops

import (
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the privacy level of events.emit", func() {
	It("is the one the host recorded for the live call", func() {
		host := &fakeEvents{}
		f := &fixture{inflight: NewInFlight(), seen: &Call{}}
		f.b = New(f.inflight, func(string, string) bool { return true }, contract.DefaultLimits())
		Expect(RegisterEvents(f.b, host)).To(Succeed())
		f.h = f.b.Handler("notes", "secret", []string{"events."})
		e := env("notes", "op1", "read", time.Now().Add(time.Minute))
		e.Authority.Actor = contract.Actor{UserID: "u", CredentialID: "c", Mode: "named-user"}
		DeferCleanup(f.inflight.BeginRuntimeChain(e, Binding{}, false, "inc", contract.EventChain{}, privacy.ZeroRetention))
		code, out := f.call("secret", "op1", "events.emit", `{"type":"notes.item.created","payload":{"id":"7"}}`)
		Expect(code).To(Equal(http.StatusOK), "%+v", out.Error)
		Expect(host.calls[0].Privacy).To(Equal(privacy.ZeroRetention))
	})
})
