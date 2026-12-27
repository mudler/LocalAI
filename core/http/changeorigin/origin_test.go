package changeorigin_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/changeorigin"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestChangeOrigin(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Change origin suite")
}

var _ = Describe("Origin of a change", func() {
	user := &auth.User{ID: "u1"}
	DescribeTable("from the credential of the request",
		func(source string, u *auth.User, want galleryop.Origin) {
			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
			if source != "" {
				c.Set("auth_source", source)
			}
			if u != nil {
				c.Set("auth_user", u)
			}
			Expect(changeorigin.Of(c)).To(Equal(want))
			Expect(galleryop.OriginFrom(changeorigin.Context(c), galleryop.Origin{})).To(Equal(want))
		},
		Entry("a session", auth.UsageSourceWeb, user, galleryop.Origin{Source: galleryop.SourcePerson, UserID: "u1"}),
		Entry("the key of an account", auth.UsageSourceAPIKey, user, galleryop.Origin{Source: galleryop.SourceAPIKey, UserID: "u1"}),
		Entry("a key of the start command", auth.UsageSourceLegacy, &auth.User{ID: "legacy-api-key"}, galleryop.Origin{Source: galleryop.SourceAPIKey}),
		Entry("a start command key in the browser", auth.UsageSourceWeb, &auth.User{ID: "legacy-api-key"}, galleryop.Origin{Source: galleryop.SourcePerson}),
		Entry("a tool of a chat", auth.UsageSourceChats, user, galleryop.Origin{Source: galleryop.SourceAssistant, UserID: "u1"}),
		Entry("no authentication", "", nil, galleryop.Origin{Source: galleryop.SourcePerson}),
	)

	DescribeTable("from the actor of an add-on change",
		func(a contract.Actor, want galleryop.Origin) { Expect(changeorigin.OfAddonActor(a)).To(Equal(want)) },
		Entry("a session", contract.Actor{UserID: "u1", CredentialID: "session:x", Mode: auth.AddonModeNamedUser}, galleryop.Origin{Source: galleryop.SourcePerson, UserID: "u1"}),
		Entry("a key", contract.Actor{UserID: "u1", CredentialID: "key:x", Mode: auth.AddonModeNamedUser}, galleryop.Origin{Source: galleryop.SourceAPIKey, UserID: "u1"}),
		Entry("a chat", contract.Actor{UserID: "u1", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}, galleryop.Origin{Source: galleryop.SourceAssistant, UserID: "u1"}),
		Entry("no accounts", contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}, galleryop.Origin{Source: galleryop.SourcePerson}),
		Entry("the server", contract.Actor{UserID: "system:auto-upgrade", CredentialID: "system:auto-upgrade", Mode: "system"}, galleryop.Origin{Source: galleryop.SourceAuto}),
		Entry("nobody", contract.Actor{}, galleryop.Origin{}),
	)
})
