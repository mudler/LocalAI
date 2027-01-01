package localai_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("InstallModelFileEndpoint", func() {
	post := func(body string) *httptest.ResponseRecorder {
		st, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()))
		Expect(err).ToNot(HaveOccurred())
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/api/models/files", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		Expect(InstallModelFileEndpoint(&config.ApplicationConfig{SystemState: st})(e.NewContext(req, rec))).To(Succeed())
		return rec
	}

	DescribeTable("answers 400 for a request that is refused before any download",
		func(body string) {
			Expect(post(body).Code).To(Equal(http.StatusBadRequest))
		},
		Entry("http uri", `{"uri":"http://example.com/a.safetensors","path":"a.safetensors"}`),
		Entry("absolute path", `{"uri":"https://example.com/a.safetensors","path":"/etc/a.safetensors"}`),
		Entry("parent segment", `{"uri":"https://example.com/a.safetensors","path":"../a.safetensors"}`),
		Entry("config file", `{"uri":"https://example.com/a.yaml","path":"a.yaml"}`),
		Entry("loopback host", `{"uri":"https://127.0.0.1/a.safetensors","path":"a.safetensors"}`),
		Entry("missing uri", `{"path":"a.safetensors"}`),
	)
})

var _ = Describe("ListModelFilesEndpoint", func() {
	var dir string

	get := func(query string) *httptest.ResponseRecorder {
		st, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/api/models/files"+query, nil)
		rec := httptest.NewRecorder()
		Expect(ListModelFilesEndpoint(&config.ApplicationConfig{SystemState: st})(e.NewContext(req, rec))).To(Succeed())
		return rec
	}

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Expect(os.Mkdir(filepath.Join(dir, "loras"), 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "loras", "a.safetensors"), []byte("abc"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "m.gguf"), []byte("a"), 0o600)).To(Succeed())
	})

	It("answers the files of a folder", func() {
		rec := get("?folder=loras")
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(MatchJSON(`{"folder":"loras","files":[{"path":"loras/a.safetensors","bytes":3,"lora":"unknown"}],"truncated":false}`))
	})

	It("passes the filters and the offset on", func() {
		Expect(get("?extension=gguf&name=m&lora=unknown").Body.String()).To(ContainSubstring(`"path":"m.gguf"`))
		Expect(get("?lora=yes").Body.String()).To(ContainSubstring(`"files":[]`))
		Expect(get("?limit=1").Body.String()).To(ContainSubstring(`"next_offset":1`))
		Expect(get("?offset=1").Body.String()).ToNot(ContainSubstring("loras/a.safetensors"))
	})

	It("passes the limit on", func() {
		Expect(get("?limit=1").Body.String()).To(ContainSubstring(`"truncated":true`))
	})

	DescribeTable("answers 400 for a bad request",
		func(query string) {
			Expect(get(query).Code).To(Equal(http.StatusBadRequest))
		},
		Entry("parent segment", "?folder=.."),
		Entry("absolute folder", "?folder=/etc"),
		Entry("limit that is not a number", "?limit=many"),
		Entry("negative limit", "?limit=-1"),
		Entry("offset that is not a number", "?offset=x"),
		Entry("negative offset", "?offset=-1"),
		Entry("unknown lora value", "?lora=maybe"),
	)

	It("answers 403 for a folder that leads out of the models directory", func() {
		Expect(os.Symlink(GinkgoT().TempDir(), filepath.Join(dir, "out"))).To(Succeed())
		Expect(get("?folder=out").Code).To(Equal(http.StatusForbidden))
	})
})
