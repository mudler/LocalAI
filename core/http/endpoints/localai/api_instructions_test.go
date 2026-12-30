package localai_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("API Instructions Endpoints", func() {
	var app *echo.Echo

	BeforeEach(func() {
		app = echo.New()
		app.GET("/api/instructions", ListAPIInstructionsEndpoint())
		app.GET("/api/instructions/:name", GetAPIInstructionEndpoint())
	})

	Context("GET /api/instructions", func() {
		It("should return all instruction definitions", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(http.StatusOK))

			var resp map[string]any
			err := json.Unmarshal(rec.Body.Bytes(), &resp)
			Expect(err).NotTo(HaveOccurred())

			Expect(resp).To(HaveKey("hint"))
			Expect(resp).To(HaveKey("instructions"))

			instructions, ok := resp["instructions"].([]any)
			Expect(ok).To(BeTrue())
			Expect(instructions).To(HaveLen(39))

			// Verify each instruction has required fields and correct URL format
			seen := map[string]bool{}
			for _, s := range instructions {
				inst, ok := s.(map[string]any)
				Expect(ok).To(BeTrue())
				Expect(inst["name"]).NotTo(BeEmpty())
				// Two entries of one name hide each other from GET /api/instructions/:name.
				Expect(seen).NotTo(HaveKey(inst["name"]), "instruction %v is listed twice", inst["name"])
				seen[inst["name"].(string)] = true
				Expect(inst["description"]).NotTo(BeEmpty())
				Expect(inst["tags"]).NotTo(BeNil())
				Expect(inst["url"]).To(HavePrefix("/api/instructions/"))
				Expect(inst["url"]).To(Equal("/api/instructions/" + inst["name"].(string)))
			}
		})

		It("should include known instruction names", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())

			instructions := resp["instructions"].([]any)
			names := make([]string, len(instructions))
			for i, s := range instructions {
				names[i] = s.(map[string]any)["name"].(string)
			}

			Expect(names).To(ContainElements(
				"addons",
				"plugins",
				"prompt-cache",
				"chats",
				"notifications",
				"workspace",
				"pages",
				"library-sources",
				"chat-inference",
				"moderation",
				"config-management",
				"model-management",
				"monitoring",
				"face-recognition",
				"forecast",
				"usage-and-billing",
				"pii-filtering",
				"middleware-admin",
				"intelligent-routing",
				"voice-library",
				"3d",
				"failover",
				"remotes",
				"p2p",
				"decisions",
				"replication",
				"motion",
				"agent-jobs",
				"collections",
				"sharing",
			))
		})
	})

	Context("GET /api/instructions/:name", func() {
		It("should return 404 for unknown instruction", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/nonexistent", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(http.StatusNotFound))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp["error"]).To(ContainSubstring("instruction not found"))
		})

		It("should return markdown by default", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/chat-inference", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(rec.Header().Get("Content-Type")).To(ContainSubstring("text/markdown"))

			body, err := io.ReadAll(rec.Body)
			Expect(err).NotTo(HaveOccurred())
			md := string(body)

			Expect(md).To(HavePrefix("# chat-inference"))
			// Should contain at least one endpoint heading
			Expect(md).To(MatchRegexp(`## (GET|POST|PUT|PATCH|DELETE) /`))
		})

		It("describes sharing a saved agent in the sharing and the chats instructions", func() {
			for _, name := range []string{"sharing", "chats"} {
				req := httptest.NewRequest(http.MethodGet, "/api/instructions/"+name, nil)
				rec := httptest.NewRecorder()
				app.ServeHTTP(rec, req)
				Expect(rec.Code).To(Equal(http.StatusOK))
				body, _ := io.ReadAll(rec.Body)
				for _, want := range []string{"POST /api/chats/agents/{id}/share", "GET /api/chats/agents/{id}/references", "GET /api/chats/agents/{id}/needs"} {
					Expect(string(body)).To(ContainSubstring(want), name)
				}
			}
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/sharing", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			body, _ := io.ReadAll(rec.Body)
			Expect(string(body)).To(ContainSubstring("agent, a saved agent"))
		})

		It("describes the background jobs of a chat and their stop route", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/chats", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK))
			body, _ := io.ReadAll(rec.Body)
			Expect(string(body)).To(ContainSubstring("GET .../{id}/loops and GET /api/chats/{id} also give jobs"))
			Expect(string(body)).To(ContainSubstring("POST /api/chats/{id}/jobs/{job}/kill"))
		})

		It("should include intro text for instructions that have one", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/chat-inference", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			body, _ := io.ReadAll(rec.Body)
			// chat-inference has an intro about streaming
			Expect(string(body)).To(ContainSubstring("stream"))
		})

		It("should advertise the LocalAI 3D generation path", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/3d", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			body, _ := io.ReadAll(rec.Body)
			Expect(string(body)).To(ContainSubstring("POST /3d/generations"))
			Expect(string(body)).NotTo(ContainSubstring("/v1/3d/generations"))
		})

		It("advertises replication administration, including policy and history", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/replication?format=json", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK))
			for _, path := range []string{"/api/replication", "/api/replication/run", "/api/replication/history"} {
				Expect(rec.Body.String()).To(ContainSubstring(path))
			}
		})

		It("should advertise the Decisions API", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/decisions", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(http.StatusOK))
			body, _ := io.ReadAll(rec.Body)
			Expect(string(body)).To(ContainSubstring("POST /v1/systemone"))
			Expect(string(body)).To(ContainSubstring("known_usecases: [decisions]"))
		})

		It("should return JSON fragment when format=json", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/chat-inference?format=json", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(http.StatusOK))

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp["name"]).To(Equal("chat-inference"))
			Expect(resp["tags"]).To(ContainElements("inference", "embeddings"))

			fragment, ok := resp["swagger_fragment"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(fragment).To(HaveKey("paths"))

			paths, ok := fragment["paths"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(paths).NotTo(BeEmpty())
		})

		It("should include referenced definitions in JSON fragment", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/chat-inference?format=json", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())

			fragment := resp["swagger_fragment"].(map[string]any)
			Expect(fragment).To(HaveKey("definitions"))

			defs, ok := fragment["definitions"].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(defs).NotTo(BeEmpty())
		})

		It("should only include paths matching the instruction tags in JSON fragment", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/instructions/config-management?format=json", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			var resp map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())

			fragment := resp["swagger_fragment"].(map[string]any)
			paths := fragment["paths"].(map[string]any)
			Expect(paths).NotTo(BeEmpty())

			// Every operation in every path should have the "config" tag
			for _, methods := range paths {
				methodMap := methods.(map[string]any)
				for _, opRaw := range methodMap {
					op := opRaw.(map[string]any)
					tags, _ := op["tags"].([]any)
					tagStrs := make([]string, len(tags))
					for i, t := range tags {
						tagStrs[i] = t.(string)
					}
					Expect(tagStrs).To(ContainElement("config"))
				}
			}
		})

		It("should produce stable output across calls", func() {
			req1 := httptest.NewRequest(http.MethodGet, "/api/instructions/chat-inference", nil)
			rec1 := httptest.NewRecorder()
			app.ServeHTTP(rec1, req1)

			req2 := httptest.NewRequest(http.MethodGet, "/api/instructions/chat-inference", nil)
			rec2 := httptest.NewRecorder()
			app.ServeHTTP(rec2, req2)

			body1, _ := io.ReadAll(rec1.Body)
			body2, _ := io.ReadAll(rec2.Body)
			Expect(string(body1)).To(Equal(string(body2)))
		})

		It("should return markdown for every defined instruction", func() {
			// First get the list
			listReq := httptest.NewRequest(http.MethodGet, "/api/instructions", nil)
			listRec := httptest.NewRecorder()
			app.ServeHTTP(listRec, listReq)

			var listResp map[string]any
			Expect(json.Unmarshal(listRec.Body.Bytes(), &listResp)).To(Succeed())

			instructions := listResp["instructions"].([]any)
			for _, s := range instructions {
				name := s.(map[string]any)["name"].(string)
				req := httptest.NewRequest(http.MethodGet, "/api/instructions/"+name, nil)
				rec := httptest.NewRecorder()
				app.ServeHTTP(rec, req)

				Expect(rec.Code).To(Equal(http.StatusOK),
					"instruction %q should return 200", name)
				body, _ := io.ReadAll(rec.Body)
				Expect(strings.TrimSpace(string(body))).NotTo(BeEmpty(),
					"instruction %q should return non-empty markdown", name)
			}
		})
	})
})
