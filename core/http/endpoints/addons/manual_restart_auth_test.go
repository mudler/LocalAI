//go:build auth

// SPDX-License-Identifier: MIT
package addons

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	manager "github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/addons/fixtures/bundles"
	"github.com/mudler/LocalAI/tests/addons/fixtures/signing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("manual review HTTP restart", func() {
	It("reads the durable result after a lost commit reply and restart", func() {
		dir := GinkgoT().TempDir()
		// The owner seals installed package directories. Restore directory modes
		// only in the disposable fixture after the owner has stopped.
		DeferCleanup(func() error {
			return filepath.WalkDir(dir, func(path string, d fs.DirEntry, e error) error {
				if e == nil && d.IsDir() {
					return os.Chmod(path, 0700)
				}
				return e
			})
		})
		owner := filepath.Join(dir, "owner")
		Expect(os.Mkdir(owner, 0700)).To(Succeed())
		ctx := context.Background()
		db, e := auth.InitDB(filepath.Join(dir, "auth.db"))
		Expect(e).NotTo(HaveOccurred())
		user := auth.User{ID: "admin", Role: auth.RoleAdmin, Status: auth.StatusActive}
		Expect(db.Create(&user).Error).To(Succeed())
		session, e := auth.CreateSession(db, user.ID, "secret")
		Expect(e).NotTo(HaveOccurred())
		a, e := signing.New()
		Expect(e).NotTo(HaveOccurred())
		check := func(ctx context.Context, act contract.Actor) error {
			return auth.ValidateAddonActor(ctx, db, act, true)
		}
		start := func() (*manager.Manager, *echo.Echo) {
			src, e := catalog.NewSources(filepath.Join(owner, "sources.json"), check, catalog.CredentialResolver{})
			Expect(e).NotTo(HaveOccurred())
			cat := catalog.Catalog{Sources: src}
			m, e := manager.NewManager(ctx, manager.OwnerConfig{InstanceID: "owner", OwnerID: "owner", StorageID: "disk", OwnerAddress: "https://owner.example", Root: owner}, cat, &packages.Installer{Root: filepath.Join(owner, "packages"), Catalog: cat, SignatureTrust: a, Host: contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, OS: "linux", Arch: "amd64"}}, check)
			Expect(e).NotTo(HaveOccurred())
			m.SetUploads(&uploads.Store{Root: filepath.Join(owner, "uploads")})
			Expect(m.Reconcile(ctx)).To(Succeed())
			store, e := hostgrants.Open(filepath.Join(GinkgoT().TempDir(), "grants.json"))
			Expect(e).NotTo(HaveOccurred())
			DeferCleanup(store.Close)
			svc, e := gateway.NewHostGrantsOwner(gateway.HostGrantsConfig{Store: store, Manager: &hgManager{}, Admin: check})
			Expect(e).NotTo(HaveOccurred())
			svc.WithFiles(m)
			gw := &gateway.Gateway{HostGrantsOwner: svc, Revalidate: check}
			app := echo.New()
			cfg := &config.ApplicationConfig{}
			cfg.Auth.APIKeyHMACSecret = "secret"
			app.Use(auth.Middleware(db, cfg))
			g := app.Group("/api/addons", BrowserProtection())
			g.POST("/files", UploadAddonFile(gw, db))
			g.POST("/files/review", ManualFileReviewAction(gw, db))
			return m, app
		}
		m, app := start()
		defer func() { _ = m.Close() }()
		raw, e := os.ReadFile("../../../../tests/addons/fixtures/packages/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		p := filepath.Join(dir, "sample.zip")
		Expect(bundles.Write(ctx, p, bundles.Bundle{Authority: a, Issuer: "https://issuer.invalid", Signer: "builder@example.invalid", AddonID: "sample", Version: "1.2.3", Library: bundle.Library{ID: "fixture", URL: "oci://registry.example/lib:latest"}, Files: map[string][]byte{"manifest.json": raw, "bin/sample": []byte("fixture")}})).To(Succeed())
		zr, e := zip.OpenReader(p)
		Expect(e).NotTo(HaveOccurred())
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, e := form.CreateFormFile("file", "sample.zip")
		Expect(e).NotTo(HaveOccurred())
		zw := zip.NewWriter(part)
		for _, f := range zr.File {
			if f.Name != bundle.SignatureName {
				Expect(zw.Copy(f)).To(Succeed())
				continue
			}
			rc, e := f.Open()
			Expect(e).NotTo(HaveOccurred())
			var sig map[string]any
			Expect(json.NewDecoder(rc).Decode(&sig)).To(Succeed())
			Expect(rc.Close()).To(Succeed())
			delete(sig["verificationMaterial"].(map[string]any), "tlogEntries")
			dst, e := zw.Create(f.Name)
			Expect(e).NotTo(HaveOccurred())
			Expect(json.NewEncoder(dst).Encode(sig)).To(Succeed())
		}
		Expect(zr.Close()).To(Succeed())
		Expect(zw.Close()).To(Succeed())
		Expect(form.Close()).To(Succeed())
		send := func(req *http.Request, confirm, ctype string) *httptest.ResponseRecorder {
			req.Host = "localhost"
			req.AddCookie(&http.Cookie{Name: "session", Value: session})
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("Sec-Fetch-Mode", "cors")
			req.Header.Set("Sec-Fetch-Dest", "empty")
			req.Header.Set(ConfirmHeader, confirm)
			req.Header.Set("Content-Type", ctype)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			return rec
		}
		rec := send(httptest.NewRequest("POST", "/api/addons/files", &body), "inspect-file", form.FormDataContentType())
		Expect(rec.Code).To(Equal(200), rec.Body.String())
		var f manager.FileView
		Expect(json.Unmarshal(rec.Body.Bytes(), &f)).To(Succeed())
		Expect(f.ManualReview).NotTo(BeNil())
		v := f.ManualReview
		action := func(action string, consent *manager.ManualFileConsent) *httptest.ResponseRecorder {
			b, e := json.Marshal(gateway.ManualReviewRequest{Action: action, Digest: v.Digest, Handle: v.Handle, Consent: consent})
			Expect(e).NotTo(HaveOccurred())
			return send(httptest.NewRequest("POST", "/api/addons/files/review", bytes.NewReader(b)), v.Digest, "application/json")
		}
		Expect(action("allow", nil).Code).To(Equal(200))
		action("commit", &manager.ManualFileConsent{Digest: v.Digest, Operations: []string{}, ConfirmInstall: true}) // deliberately discard reply
		Expect(m.Close()).To(Succeed())
		m, app = start()
		rec = action("status", nil)
		Expect(rec.Code).To(Equal(200))
		var out manager.ManualFileReview
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		Expect(out.State).To(Equal("installed"))
		st, e := m.Status(ctx, "sample")
		Expect(e).NotTo(HaveOccurred())
		Expect(st.Generations).To(HaveLen(1))
		Expect(st.Generations[0].Receipt.Digest).To(Equal(v.Digest))
		v.Handle = strings.Repeat("a", 26)
		rec = action("status", nil)
		Expect(rec.Code).To(Equal(404))
		Expect(rec.Body.String()).To(ContainSubstring("review_outcome_unavailable"))
	})
})
