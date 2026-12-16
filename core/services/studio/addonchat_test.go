package studio_test

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A model call of an add-on (model.chat) through the real in-process
// transport: the route sees the owner and a request that runs no server tool,
// and each refusal reaches the add-on as something it can act on.
var _ = Describe("a model call of an add-on", func() {
	type seen struct {
		user     string
		toolsOff bool
		body     string
	}
	rig := func(status int, header map[string]string, answer string) (*studio.Service, *seen) {
		got := &seen{}
		p := provider.New()
		p.Transport().SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if u, ok := auth.InternalUser(r.Context()); ok {
				got.user = u.ID
			}
			got.toolsOff = auth.ServerToolsOff(r.Context())
			raw, _ := io.ReadAll(r.Body)
			got.body = string(raw)
			for k, v := range header {
				w.Header().Set(k, v)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, answer)
		}))
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err := studio.New(studio.Deps{Store: st, Provider: p, StateDir: GinkgoT().TempDir(),
			Users: func(_ context.Context, id string) (*auth.User, error) {
				if id != "alice" {
					return nil, errors.New("no such user")
				}
				return &auth.User{ID: id, Status: auth.StatusActive}, nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(context.Background()) })
		return svc, got
	}
	ask := func(svc *studio.Service, owner string) ([]byte, error) {
		return svc.AddonChat(context.Background(), owner, []byte(`{"model":"m1","messages":[{"role":"user","content":"hi"}],"stream":false}`))
	}
	// mapped is the error the add-on gets: the application passes a refusal
	// of the route to hostops.ChatRefusal.
	mapped := func(err error) error {
		if r := (*studio.AddonChatRefusal)(nil); errors.As(err, &r) {
			return hostops.ChatRefusal(r.Status, r.Message, r.Loading)
		}
		return err
	}

	It("runs as the owner with no server tool", func() {
		svc, got := rig(200, nil, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		out, err := ask(svc, "alice")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(ContainSubstring(`"ok"`))
		Expect(got.user).To(Equal("alice"))
		Expect(got.toolsOff).To(BeTrue(), "the route must run no MCP or other server tool for an add-on")
	})

	It("refuses an owner who is not an active account without calling the route", func() {
		svc, got := rig(200, nil, `{}`)
		_, err := ask(svc, "mallory")
		Expect(mapped(err)).To(MatchError(ContainSubstring("not allowed")))
		Expect(got.body).To(BeEmpty())
	})

	DescribeTable("maps each refusal of the route",
		func(status int, header map[string]string, answer string, check func(error)) {
			svc, _ := rig(status, header, answer)
			_, err := ask(svc, "alice")
			Expect(err).To(HaveOccurred())
			r := (*studio.AddonChatRefusal)(nil)
			Expect(errors.As(err, &r)).To(BeTrue(), "every refusal keeps its status: %v", err)
			Expect(r.Status).To(Equal(status))
			check(mapped(err))
		},
		Entry("403: the model list", 403, nil, `{"error":{"message":"model not allowed","type":"forbidden"}}`, func(err error) {
			Expect(err.Error()).To(ContainSubstring("not allowed"))
		}),
		Entry("429: the quota", 429, map[string]string{"Retry-After": "3600"}, `{"error":{"message":"quota exceeded","type":"quota_exceeded"}}`, func(err error) {
			Expect(errors.Is(err, hostops.ErrConflict)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring("quota"))
		}),
		Entry("400: a request the model cannot take", 400, nil, `{"error":{"message":"response_format is not supported"}}`, func(err error) {
			Expect(errors.Is(err, hostops.ErrBadRequest)).To(BeTrue())
			Expect(err.Error()).To(ContainSubstring("response_format is not supported"))
		}),
		Entry("503: a model that is loading", 503, nil, `{"error":{"code":"model_loading","message":"loading"}}`, func(err error) {
			Expect(err.Error()).To(ContainSubstring("loading"))
		}),
		Entry("500: a server error, whose text stays in the log", 500, nil, `{"error":{"message":"open /srv/models/secret.gguf: no such file"}}`, func(err error) {
			Expect(err.Error()).To(ContainSubstring("the model failed to answer"))
			Expect(err.Error()).NotTo(ContainSubstring("/srv/models"))
		}),
	)
})
