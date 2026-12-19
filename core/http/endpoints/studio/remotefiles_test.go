package studio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/p2pshare"
)

// fakeRemote answers the remote files calls.
type fakeRemote struct {
	list p2pshare.Listing
	file p2pshare.Fetched
	err  error
	refs []string
}

func (f *fakeRemote) ListRemote(_ context.Context, ref, _ string) (p2pshare.Listing, error) {
	f.refs = append(f.refs, ref)
	return f.list, f.err
}

func (f *fakeRemote) FetchRemote(_ context.Context, ref, _ string) (p2pshare.Fetched, error) {
	f.refs = append(f.refs, ref)
	return f.file, f.err
}

var _ = Describe("remote shares in the files routes", func() {
	var (
		fake *fakeRemote
		e    *echo.Echo
		role string
	)

	BeforeEach(func() {
		fake = &fakeRemote{}
		role = auth.RoleAdmin
		// No chats service: the remote parameter is answered before it is used.
		h := &Handlers{remote: fake}
		e = echo.New()
		e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				c.Set("auth_user", &auth.User{ID: "u", Role: role})
				return next(c)
			}
		})
		e.GET("/files", h.ListFiles)
		e.GET("/files/content", h.GetFileContent)
		e.PUT("/files/content", h.PutFileContent)
		e.DELETE("/files", h.DeleteFile)
		e.POST("/files/folders", h.CreateFolder)
		e.POST("/files/move", h.MoveFile)
	})

	do := func(method, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
		return rec
	}

	It("lists a mounted folder, read-only, with the paths under the folder", func() {
		fake.list = p2pshare.Listing{Entries: []p2pshare.Entry{{Name: "a.txt", Kind: "file", Size: 5, Modified: time.Unix(10, 0)}, {Name: "sub", Kind: "dir"}}}
		rec := do(http.MethodGet, "/files?remote=peer:share&path=/docs")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(fake.refs).To(Equal([]string{"peer:share"}))
		Expect(rec.Body.String()).To(And(
			ContainSubstring(`"path":"/docs/a.txt"`), ContainSubstring(`"read_only":true`), Not(ContainSubstring("stale"))))
	})

	It("says when the cache answered and when the path is relayed", func() {
		fake.list = p2pshare.Listing{Result: p2pshare.Result{Stale: true, Relayed: true}}
		rec := do(http.MethodGet, "/files?remote=peer:share")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(And(ContainSubstring(`"stale":true`), ContainSubstring(`"relayed":true`), ContainSubstring("direct connection")))
	})

	It("serves a pulled file as a download, never inline", func() {
		p := filepath.Join(GinkgoT().TempDir(), "blob")
		Expect(os.WriteFile(p, []byte("<html>hi</html>"), 0o600)).To(Succeed())
		fake.file = p2pshare.Fetched{Path: p, Entry: p2pshare.Entry{Name: "page.html", Kind: "file"}, Result: p2pshare.Result{Stale: true}}
		rec := do(http.MethodGet, "/files/content?remote=peer:share&path=page.html&inline=1")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/octet-stream"))
		Expect(rec.Header().Get("Content-Disposition")).To(HavePrefix("attachment"))
		Expect(rec.Header().Get("X-Remote-Stale")).To(Equal("1"))
		Expect(rec.Body.String()).To(Equal("<html>hi</html>"))
	})

	DescribeTable("maps the errors of a remote share",
		func(err error, status int, typ string) {
			fake.err = err
			rec := do(http.MethodGet, "/files?remote=peer:share")
			Expect(rec.Code).To(Equal(status))
			Expect(rec.Body.String()).To(ContainSubstring(typ))
		},
		Entry("revoked", p2pshare.ErrRevoked, http.StatusNotFound, "share_revoked"),
		Entry("offline with nothing cached", p2pshare.ErrOffline, http.StatusBadGateway, "owner_offline"),
		Entry("relayed", p2pshare.ErrRelayed, http.StatusConflict, "relayed_path"),
		Entry("not mounted", p2pshare.ErrNotFound, http.StatusNotFound, "not_found"),
	)

	It("is for administrators", func() {
		role = auth.RoleUser
		Expect(do(http.MethodGet, "/files?remote=peer:share").Code).To(Equal(http.StatusNotFound))
		Expect(fake.refs).To(BeEmpty())
	})

	It("refuses every write that names a remote share", func() {
		for method, target := range map[string]string{
			http.MethodPut:    "/files/content?remote=peer:share&path=x",
			http.MethodDelete: "/files?remote=peer:share&path=x",
		} {
			Expect(do(method, target).Code).To(Equal(http.StatusForbidden), method)
		}
		Expect(do(http.MethodPost, "/files/folders?remote=peer:share").Code).To(Equal(http.StatusForbidden))
		Expect(do(http.MethodPost, "/files/move?remote=peer:share").Code).To(Equal(http.StatusForbidden))
	})

	It("answers that sharing is off when no service is wired", func() {
		e2 := echo.New()
		h := &Handlers{}
		e2.GET("/files", h.ListFiles)
		rec := httptest.NewRecorder()
		e2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/files?remote=peer:share", nil))
		Expect(rec.Code).To(Equal(http.StatusConflict))
	})
})
