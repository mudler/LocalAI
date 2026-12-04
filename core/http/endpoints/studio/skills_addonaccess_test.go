// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing/fstest"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
)

var _ = Describe("the skill of an add-on the user may not use", func() {
	ctx := context.Background()
	var checkErr error
	var e *echo.Echo

	BeforeEach(func() {
		checkErr = nil
		b, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).NotTo(HaveOccurred())
		ws, err := jsonstore.New(filepath.Join(GinkgoT().TempDir(), "ws"), b, jsonstore.Options{Admin: files.AdminPrincipal})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(ws.Close()).To(Succeed()) })
		f := files.New(ws, files.WithAddonAccess(func(_ context.Context, _, addonID string) (bool, error) {
			return addonID == "a", checkErr
		}))
		for _, id := range []string{"a", "b"} {
			Expect(f.SyncAddonSkills(ctx, id, fstest.MapFS{
				"s/SKILL.md": {Data: []byte("---\nname: s\ndescription: of " + id + "\n---\nbody\n")},
			})).To(Succeed())
		}
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err := studiosvc.New(studiosvc.Deps{Store: st, Files: f, Provider: provider.New(), StateDir: GinkgoT().TempDir(), Harness: studiotest.NewGateHarness()})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(ctx) })
		h := New(svc, nil)
		e = echo.New()
		e.GET("/api/chats/skills/:layer/:name", h.GetSkill)
	})
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		c := e.NewContext(req, w)
		c.Set("auth_user", &auth.User{ID: "alice", Role: auth.RoleUser})
		e.Router().Find(http.MethodGet, req.URL.Path, c)
		Expect(c.Handler()(c)).To(Succeed())
		return w
	}

	It("answers as for an add-on that is not installed", func() {
		Expect(get("/api/chats/skills/addon/s?addon=a").Code).To(Equal(http.StatusOK))
		refused, unknown := get("/api/chats/skills/addon/s?addon=b"), get("/api/chats/skills/addon/s?addon=zzz")
		Expect(unknown.Code).To(Equal(http.StatusNotFound))
		Expect(refused.Code).To(Equal(unknown.Code))
		Expect(refused.Body.String()).To(Equal(unknown.Body.String()))
	})

	It("answers 503 when the access cannot be checked", func() {
		checkErr = errors.New("store down")
		w := get("/api/chats/skills/addon/s?addon=a")
		Expect(w.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(w.Body.String()).NotTo(ContainSubstring("body"))
	})
})
