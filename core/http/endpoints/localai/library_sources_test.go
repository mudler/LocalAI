package localai_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The routes sit behind auth.RequireAdmin, as RegisterLocalAIRoutes wires them.
var _ = Describe("Library source routes", func() {
	var (
		app      *echo.Echo
		dir      string
		store    *catalog.Sources
		applied  int
		official bool
		dropped  []string
	)

	// call sends one request as the given role ("" = not signed in).
	call := func(role, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if role != "" {
			req.Header.Set("X-Test-Role", role)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	list := func() (sources []map[string]any) {
		rec := call(auth.RoleAdmin, http.MethodGet, "/api/library/sources", "")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var resp struct {
			Sources []map[string]any `json:"sources"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		return resp.Sources
	}
	find := func(id string) map[string]any {
		for _, s := range list() {
			if s["id"] == id {
				return s
			}
		}
		return nil
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		var err error
		store, err = library.Open(dir, true, false)
		Expect(err).NotTo(HaveOccurred())
		applied, official, dropped = 0, true, nil
		app = echo.New()
		app.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				if role := c.Request().Header.Get("X-Test-Role"); role != "" {
					c.Set("auth_user", &auth.User{ID: "u-" + role, Role: role})
				}
				return next(c)
			}
		})
		e := LibrarySourcesEndpoints{Admin: library.LocalAdmin{
			Store:    func() (*catalog.Sources, error) { return store, nil },
			Official: func() bool { return official },
			Applied:  func(d ...string) error { applied++; dropped = append(dropped, d...); return nil },
		}}
		admin := auth.RequireAdmin()
		app.GET("/api/library/sources", e.List(), admin)
		app.POST("/api/library/sources", e.Add(), admin)
		app.POST("/api/library/sources/:id/enable", e.SetEnabled(true), admin)
		app.POST("/api/library/sources/:id/disable", e.SetEnabled(false), admin)
		app.PUT("/api/library/sources/:id", e.Update(), admin)
		app.DELETE("/api/library/sources/:id", e.Remove(), admin)
	})

	It("refuses every route to a caller who is not an administrator", func() {
		routes := [][2]string{
			{http.MethodGet, "/api/library/sources"},
			{http.MethodPost, "/api/library/sources"},
			{http.MethodPost, "/api/library/sources/localai-backends/enable"},
			{http.MethodPost, "/api/library/sources/localai-backends/disable"},
			{http.MethodDelete, "/api/library/sources/localai-backends"},
		}
		for _, r := range routes {
			Expect(call(auth.RoleUser, r[0], r[1], `{"kind":"model","url":"https://example.org/m.yaml"}`).Code).To(Equal(http.StatusForbidden), r[0]+" "+r[1])
			Expect(call("", r[0], r[1], `{}`).Code).To(Equal(http.StatusUnauthorized), r[0]+" "+r[1])
		}
		// Nothing was changed by the refused calls.
		Expect(applied).To(BeZero())
		Expect(find("localai-backends")["enabled"]).To(BeTrue())
		Expect(find("localai-backends")["removed"]).To(BeFalse())
	})

	It("lists the sources of all three kinds with their flags", func() {
		kinds := map[any]bool{}
		for _, s := range list() {
			kinds[s["kind"]] = true
			Expect(s["default"]).To(BeTrue())
			Expect(s["removed"]).To(BeFalse())
			Expect(s["suspended"]).To(BeFalse())
		}
		Expect(find("official")["enabled"]).To(BeTrue())
		Expect(find("localai-backends")["enabled"]).To(BeTrue())
		Expect(kinds).To(HaveKey("addon"))
		Expect(kinds).To(HaveKey("backend"))
		Expect(kinds).To(HaveKey("model"))
	})

	It("adds an oci:// add-on source that pins its signer and shows only the issuer and the identity", func() {
		body := `{"kind":"addon","id":"fixture","url":"oci://registry.example/fixture-addon/library:1","issuer":"https://issuer.example","identity":"signer@registry.example"}`
		rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", body)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		var created map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &created)).To(Succeed())
		Expect(created["policy"]).To(Equal(map[string]any{"requireSignature": true, "issuer": "https://issuer.example", "identity": "signer@registry.example"}))
		Expect(created).ToNot(HaveKey("identityRegex"))
		e, ok := store.Entries(), false
		for _, s := range e {
			if s.ID == "fixture" {
				ok = true
				Expect(s.Policy).To(Equal(catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.example", Identity: "signer@registry.example"}))
			}
		}
		Expect(ok).To(BeTrue())
	})

	It("adds an oci:// add-on source that names its signer by a pattern pinned to a source repository", func() {
		body := `{"kind":"addon","id":"fixture","url":"oci://registry.example/fixture-addon/library:1","issuer":"https://issuer.example","identity_regex":"^https://github\\.com/example-org/shared/.+$","source_repository":"https://github.com/example-org/example-repo"}`
		rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", body)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		want := catalog.VerificationPolicy{RequireSignature: true, Issuer: "https://issuer.example", IdentityRegex: `^https://github\.com/example-org/shared/.+$`, SourceRepository: "https://github.com/example-org/example-repo"}
		found := false
		for _, s := range store.Entries() {
			if s.ID == "fixture" {
				found = true
				Expect(s.Policy).To(Equal(want))
			}
		}
		Expect(found).To(BeTrue())
	})

	It("refuses a pattern without a source repository with a plain message", func() {
		body := `{"kind":"addon","url":"oci://registry.example/a:1","issuer":"https://issuer.example","identity_regex":"^https://github\\.com/example-org/shared/.+$"}`
		rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", body)
		Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring("source_repository"))
		Expect(applied).To(BeZero())
	})

	It("refuses a half policy and a policy on another kind of source", func() {
		for _, body := range []string{
			`{"kind":"addon","url":"oci://registry.example/a:1","issuer":"https://issuer.example"}`,
			`{"kind":"addon","url":"oci://registry.example/a:1","identity":"signer@registry.example"}`,
			`{"kind":"addon","url":"https://registry.example/index.yaml","issuer":"https://issuer.example","identity":"signer@registry.example"}`,
			`{"kind":"backend","url":"oci://registry.example/a:1","issuer":"https://issuer.example","identity":"signer@registry.example"}`,
		} {
			rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", body)
			Expect(rec.Code).To(Equal(http.StatusBadRequest), body+" "+rec.Body.String())
		}
		Expect(applied).To(BeZero())
	})

	It("adds a model source of the user and refuses the same URL twice", func() {
		rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", `{"kind":"model","format":"gallery","name":"Team Models","url":"https://example.org/models.yaml"}`)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		var created map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &created)).To(Succeed())
		Expect(created).To(HaveKeyWithValue("id", "team-models"))
		Expect(created).To(HaveKeyWithValue("kind", "model"))
		Expect(created).To(HaveKeyWithValue("default", false))
		Expect(applied).To(Equal(1))

		// The file the CLI reads has it.
		again, err := library.Open(dir, true, false)
		Expect(err).NotTo(HaveOccurred())
		found := false
		for _, i := range library.List(again) {
			found = found || i.ID == "team-models"
		}
		Expect(found).To(BeTrue())

		dup := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", `{"kind":"model","format":"gallery","id":"other","url":"https://example.org/models.yaml"}`)
		Expect(dup.Code).To(Equal(http.StatusConflict), dup.Body.String())
		taken := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", `{"kind":"model","id":"team-models","url":"https://example.org/other.yaml"}`)
		Expect(taken.Code).To(Equal(http.StatusConflict), taken.Body.String())
	})

	It("refuses a bad kind, format, id or URL", func() {
		for _, body := range []string{
			`{"kind":"nope","url":"https://example.org/m.yaml"}`,
			`{"kind":"model","format":"zip","url":"https://example.org/m.yaml"}`,
			`{"kind":"model","url":""}`,
			`{"kind":"model","id":"Bad Id","url":"https://example.org/m.yaml"}`,
			`{"kind":"model","url":"ftp://example.org/m.yaml"}`,
			`not json`,
		} {
			Expect(call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", body).Code).To(Equal(http.StatusBadRequest), body)
		}
		Expect(applied).To(BeZero())
	})

	It("disables and enables a default without removing it", func() {
		rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources/localai-backends/disable", "")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(find("localai-backends")).To(And(HaveKeyWithValue("enabled", false), HaveKeyWithValue("removed", false)))
		Expect(call(auth.RoleAdmin, http.MethodPost, "/api/library/sources/localai-backends/enable", "").Code).To(Equal(http.StatusOK))
		Expect(find("localai-backends")).To(HaveKeyWithValue("enabled", true))
		Expect(call(auth.RoleAdmin, http.MethodPost, "/api/library/sources/nope/disable", "").Code).To(Equal(http.StatusNotFound))
	})

	It("leaves a tombstone for a removed default, as the CLI does, and deletes a source of the user", func() {
		rec := call(auth.RoleAdmin, http.MethodDelete, "/api/library/sources/localai-backends", "")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring(`"tombstone":true`))
		tomb := find("localai-backends")
		Expect(tomb).To(And(HaveKeyWithValue("removed", true), HaveKeyWithValue("enabled", false), HaveKeyWithValue("default", true)))

		// A restart seeds the defaults again; the tombstone stays.
		again, err := library.Open(dir, true, false)
		Expect(err).NotTo(HaveOccurred())
		for _, i := range library.List(again) {
			if i.ID == "localai-backends" {
				Expect(i.Removed).To(BeTrue())
			}
		}
		// Removing it again finds nothing to remove; enabling brings it back.
		Expect(call(auth.RoleAdmin, http.MethodDelete, "/api/library/sources/localai-backends", "").Code).To(Equal(http.StatusNotFound))
		Expect(call(auth.RoleAdmin, http.MethodPost, "/api/library/sources/localai-backends/enable", "").Code).To(Equal(http.StatusOK))
		Expect(find("localai-backends")).To(And(HaveKeyWithValue("removed", false), HaveKeyWithValue("enabled", true)))

		Expect(call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", `{"kind":"backend","format":"gallery","id":"mine","url":"https://example.org/b.yaml"}`).Code).To(Equal(http.StatusCreated))
		del := call(auth.RoleAdmin, http.MethodDelete, "/api/library/sources/mine", "")
		Expect(del.Code).To(Equal(http.StatusOK))
		Expect(del.Body.String()).To(ContainSubstring(`"tombstone":false`))
		// The server drops the gallery of a deleted source by its address; a
		// tombstone keeps its record, so nothing is dropped for it.
		Expect(dropped).To(Equal([]string{"https://example.org/b.yaml"}))
		Expect(find("mine")).To(BeNil())
	})

	It("shows the defaults as off and suspended while the official libraries are off", func() {
		store.SetOfficial(false)
		official = false
		for _, s := range list() {
			Expect(s).To(HaveKeyWithValue("enabled", false))
			Expect(s).To(HaveKeyWithValue("suspended", true))
			Expect(s).To(HaveKeyWithValue("default", true))
		}
		rec := call(auth.RoleAdmin, http.MethodGet, "/api/library/sources", "")
		Expect(rec.Body.String()).To(ContainSubstring(`"officialLibraries":false`))
	})

	It("carries the conflict message for sources that list one entry", func() {
		serve := func(id string) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = catalog.WriteIndex(w, []catalog.Release{{ID: id, Name: id, Version: "1.0.0", Artifact: "oci://registry.example/" + id, Digest: "sha256:" + strings.Repeat("a", 64), OS: "linux", Arch: "amd64"}})
			}))
			DeferCleanup(srv.Close)
			return srv.URL
		}
		for _, id := range []string{"first", "second"} {
			// The route refuses an add-on library over plain http on this machine, so add it to the store.
			_, err := library.AddWithMirrors(store, catalog.KindAddon, serve("tables"), id, "", "", nil)
			Expect(err).NotTo(HaveOccurred())
			_, err = store.Refresh(GinkgoT().Context(), id)
			Expect(err).NotTo(HaveOccurred())
		}
		for _, id := range []string{"first", "second"} {
			msg, _ := find(id)["conflict"].(string)
			Expect(msg).To(ContainSubstring(`"tables"`))
			Expect(msg).To(ContainSubstring("two of your library sources"))
		}
		Expect(find("first")).NotTo(BeNil())
	})

	It("stores mirrors on add, returns them in the list and replaces them with a PUT", func() {
		rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", `{"kind":"model","format":"gallery","id":"team","url":"https://example.org/m.yaml","mirrors":[" https://mirror.example/m.yaml ","github:org/repo/m.yaml@main",""]}`)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		Expect(find("team")["mirrors"]).To(Equal([]any{"https://mirror.example/m.yaml", "github:org/repo/m.yaml@main"}))
		rec = call(auth.RoleAdmin, http.MethodPut, "/api/library/sources/team", `{"mirrors":["oci://registry.example/m"]}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(find("team")["mirrors"]).To(Equal([]any{"oci://registry.example/m"}))
		rec = call(auth.RoleAdmin, http.MethodPut, "/api/library/sources/team", `{"mirrors":[]}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(find("team")).NotTo(HaveKey("mirrors"))
	})

	It("refuses a mirror that is not an accepted address, and mirrors on an add-on source", func() {
		for _, body := range []string{
			`{"kind":"model","url":"https://example.org/m.yaml","mirrors":["ftp://x/m.yaml"]}`,
			`{"kind":"model","url":"https://example.org/m.yaml","mirrors":["https://a b/m.yaml"]}`,
			`{"kind":"model","url":"https://example.org/m.yaml","mirrors":["1","2","3","4","5","6","7","8","9"]}`,
			`{"kind":"addon","url":"https://example.org/a.yaml","mirrors":["https://mirror.example/a.yaml"]}`,
		} {
			rec := call(auth.RoleAdmin, http.MethodPost, "/api/library/sources", body)
			Expect(rec.Code).To(Equal(http.StatusBadRequest), body+" "+rec.Body.String())
		}
		Expect(call(auth.RoleAdmin, http.MethodPut, "/api/library/sources/localai-backends", `{"mirrors":["file"]}`).Code).To(Equal(http.StatusBadRequest))
		Expect(call(auth.RoleAdmin, http.MethodPut, "/api/library/sources/nope", `{"mirrors":[]}`).Code).To(Equal(http.StatusNotFound))
		Expect(find("localai-backends")).NotTo(HaveKey("mirrors"))
	})

	Describe("PUT a new url", func() {
		put := func(id, body string) *httptest.ResponseRecorder {
			return call(auth.RoleAdmin, http.MethodPut, "/api/library/sources/"+id, body)
		}
		BeforeEach(func() {
			Expect(store.AddUser(catalog.Source{ID: "lib", Name: "Lib", URL: "https://a.example/index.yaml", Enabled: true})).To(Succeed())
			Expect(store.AddUser(catalog.Source{ID: "gal", Name: "Gal", URL: "https://g.example/g.yaml", Enabled: true, Kind: catalog.KindModel, Format: catalog.FormatGallery, Mirrors: []string{"https://m.example/g.yaml"}})).To(Succeed())
			Expect(store.AddUser(catalog.Source{ID: "pinned", Name: "Pinned", URL: "https://p.example/index.yaml", Enabled: true, Fixed: true})).To(Succeed())
		})

		It("stores the url, returns the source and drops the old address from the readers", func() {
			rec := put("lib", `{"url":" https://b.example/index.yaml "}`)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			var in map[string]any
			Expect(json.Unmarshal(rec.Body.Bytes(), &in)).To(Succeed())
			Expect(in).To(HaveKeyWithValue("url", "https://b.example/index.yaml"))
			Expect(in).To(HaveKeyWithValue("name", "Lib"))
			Expect(find("lib")["url"]).To(Equal("https://b.example/index.yaml"))
			Expect(dropped).To(ConsistOf("https://a.example/index.yaml"))
			Expect(applied).To(BeNumerically(">", 0))
			// It survives a restart.
			reopened, err := library.Open(dir, true, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(library.URLOf(reopened, "lib")).To(Equal("https://b.example/index.yaml"))
		})

		It("leaves the fields that are not in the request as they are", func() {
			Expect(put("gal", `{"url":"https://h.example/g.yaml"}`).Code).To(Equal(http.StatusOK))
			Expect(find("gal")["mirrors"]).To(Equal([]any{"https://m.example/g.yaml"}))
			Expect(put("gal", `{"mirrors":[]}`).Code).To(Equal(http.StatusOK))
			Expect(find("gal")["url"]).To(Equal("https://h.example/g.yaml"))
			Expect(find("gal")).NotTo(HaveKey("mirrors"))
			Expect(find("gal")["name"]).To(Equal("Gal"))
			Expect(find("gal")["enabled"]).To(BeTrue())
			Expect(dropped).To(ConsistOf("https://g.example/g.yaml"), "only the url change names a dropped address")
		})

		It("changes the url and the mirrors together, or neither", func() {
			Expect(put("gal", `{"url":"https://h.example/g.yaml","mirrors":["https://m2.example/g.yaml"]}`).Code).To(Equal(http.StatusOK))
			Expect(find("gal")["url"]).To(Equal("https://h.example/g.yaml"))
			Expect(find("gal")["mirrors"]).To(Equal([]any{"https://m2.example/g.yaml"}))
			Expect(put("gal", `{"url":"https://i.example/g.yaml","mirrors":["ftp://x"]}`).Code).To(Equal(http.StatusBadRequest))
			Expect(find("gal")["url"]).To(Equal("https://h.example/g.yaml"))
		})

		DescribeTable("refuses a request that cannot be applied",
			func(id, body string, code int) {
				before := find(id)
				rec := put(id, body)
				Expect(rec.Code).To(Equal(code), rec.Body.String())
				Expect(rec.Body.String()).To(ContainSubstring(`"message"`))
				Expect(find(id)).To(Equal(before), "a refused change stores nothing")
				Expect(dropped).To(BeEmpty())
			},
			Entry("a scheme the source cannot read", "lib", `{"url":"ftp://x.example/index.yaml"}`, http.StatusBadRequest),
			Entry("a path for a library index", "lib", `{"url":"/etc/index.yaml"}`, http.StatusBadRequest),
			Entry("an empty url", "lib", `{"url":""}`, http.StatusBadRequest),
			Entry("a blank url", "lib", `{"url":"  "}`, http.StatusBadRequest),
			Entry("an add-on library on this machine over plain http", "lib", `{"url":"http://127.0.0.1:9/index.yaml"}`, http.StatusBadRequest),
			Entry("nothing to change", "lib", `{}`, http.StatusBadRequest),
			Entry("a body that is not JSON", "lib", `[`, http.StatusBadRequest),
			Entry("the address of another source of the kind", "lib", `{"url":"https://p.example/index.yaml"}`, http.StatusConflict),
			Entry("a fixed source", "pinned", `{"url":"https://other.example/index.yaml"}`, http.StatusConflict),
			Entry("an unknown id", "nope", `{"url":"https://b.example/index.yaml"}`, http.StatusNotFound),
		)

		It("says why a fixed source cannot move, and still takes its own address", func() {
			rec := put("pinned", `{"url":"https://other.example/index.yaml"}`)
			Expect(rec.Body.String()).To(ContainSubstring("fixed"))
			Expect(put("pinned", `{"url":"https://p.example/index.yaml"}`).Code).To(Equal(http.StatusOK))
			Expect(dropped).To(BeEmpty())
		})

		It("does not let a user who is not an administrator change it", func() {
			Expect(call(auth.RoleUser, http.MethodPut, "/api/library/sources/lib", `{"url":"https://b.example/index.yaml"}`).Code).To(Equal(http.StatusForbidden))
			Expect(find("lib")["url"]).To(Equal("https://a.example/index.yaml"))
		})
	})
})
