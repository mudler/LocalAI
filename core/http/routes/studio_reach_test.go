//go:build auth

package routes_test

import (
	"context"
	"net/http"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/datareach"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Chats reach routes", func() {
	var (
		s      *studioServer
		remote bool
	)
	BeforeEach(func() {
		remote = false
		s = newStudioServerWith(nil, func(d *studio.Deps) {
			d.IsAdmin = func(_ context.Context, user string) bool { return user == "root" }
			d.ModelReach = func(model string) []datareach.ModelHop {
				switch {
				case model == "test-model" && remote:
					return []datareach.ModelHop{{Model: model, Found: true, Backend: "cloud-proxy", Remote: true, Upstream: "api.example.com"}}
				case model == "test-model":
					return []datareach.ModelHop{{Model: model, Found: true, Backend: "llama-cpp"}}
				}
				return []datareach.ModelHop{{Model: model}}
			}
		})
	})

	DescribeTable("require authentication",
		func(path string) {
			Expect(s.do("", http.MethodGet, path, nil).Code).To(Equal(http.StatusUnauthorized))
		},
		Entry("chat", "/api/chats/c1/reach"),
		Entry("draft", "/api/chats/draft/reach"),
	)

	It("says a chat on a local model with nothing that reaches outside is local", func() {
		id := s.create("alice")
		rec := s.do("alice", http.MethodGet, "/api/chats/"+id+"/reach", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v := decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("level", "local"))
		Expect(v["reasons"]).To(ContainElement(SatisfyAll(
			HaveKeyWithValue("code", "model_local"), HaveKeyWithValue("subject", "test-model"), HaveKeyWithValue("detail", "llama-cpp"))))
		// Another user's chat is not found.
		Expect(s.do("bob", http.MethodGet, "/api/chats/"+id+"/reach", nil).Code).To(Equal(http.StatusNotFound))
	})

	It("says a new chat on a proxied model leaves the server, and shows the upstream to administrators only", func() {
		remote = true
		rec := s.do("alice", http.MethodGet, "/api/chats/draft/reach?model=test-model", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v := decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("level", "remote"))
		reasons := v["reasons"].([]any)
		Expect(reasons[0]).To(SatisfyAll(HaveKeyWithValue("code", "model_proxy"), HaveKeyWithValue("detail", "cloud-proxy"), Not(HaveKey("upstream"))))

		rec = s.do("root", http.MethodGet, "/api/chats/draft/reach?model=test-model", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(decodeJSON(rec)["reasons"].([]any)[0]).To(HaveKeyWithValue("upstream", "api.example.com"))
	})

	It("never says local when the model is not known", func() {
		rec := s.do("alice", http.MethodGet, "/api/chats/draft/reach", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(decodeJSON(rec)).To(HaveKeyWithValue("level", "remote"))
	})
})
