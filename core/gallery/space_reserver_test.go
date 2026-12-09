package gallery_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/system"
)

var _ = Describe("InstallModel space reserver", func() {
	var (
		modelsPath string
		state      *system.SystemState
		srv        *httptest.Server
		cfg        gallery.ModelConfig
		gets       int
		heads      int
	)

	BeforeEach(func() {
		modelsPath = GinkgoT().TempDir()
		var err error
		state, err = system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())
		gets, heads = 0, 0
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				gets++
			}
			if r.Method == http.MethodHead {
				heads++
			}
			http.ServeContent(w, r, "w.bin", timeZero, byteReader(make([]byte, 4096)))
		}))
		cfg = gallery.ModelConfig{
			Name:  "m",
			Files: []gallery.File{{Filename: "m/w.bin", URI: srv.URL + "/w.bin"}},
		}
	})

	AfterEach(func() { srv.Close() })

	It("asks for the size of the files before it downloads", func() {
		var asked int64
		_, err := gallery.InstallModel(context.Background(), state, "m", &cfg, nil, nil, false,
			gallery.WithSpaceReserver(func(_ context.Context, n int64) error { asked = n; return nil }))
		Expect(err).ToNot(HaveOccurred())
		Expect(asked).To(Equal(int64(4096)))
		Expect(filepath.Join(modelsPath, "m", "w.bin")).To(BeARegularFile())
	})

	It("stops the install without a download when the reserver refuses", func() {
		boom := errors.New("storage limit")
		_, err := gallery.InstallModel(context.Background(), state, "m", &cfg, nil, nil, false,
			gallery.WithSpaceReserver(func(context.Context, int64) error { return boom }))
		Expect(err).To(MatchError(boom))
		Expect(gets).To(BeZero())
		Expect(filepath.Join(modelsPath, "m", "w.bin")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(modelsPath, "m.yaml")).NotTo(BeAnExistingFile())
	})

	It("does not size the files while the gate is closed", func() {
		called := false
		_, err := gallery.InstallModel(context.Background(), state, "m", &cfg, nil, nil, false,
			gallery.WithSpaceReserver(func(context.Context, int64) error { called = true; return nil }),
			gallery.WithSpaceReserverGate(func() bool { return false }))
		Expect(err).ToNot(HaveOccurred())
		Expect(called).To(BeFalse())
		Expect(heads).To(BeZero())
		Expect(filepath.Join(modelsPath, "m", "w.bin")).To(BeARegularFile())
	})

	It("sizes the files while the gate is open", func() {
		var asked int64
		_, err := gallery.InstallModel(context.Background(), state, "m", &cfg, nil, nil, false,
			gallery.WithSpaceReserver(func(_ context.Context, n int64) error { asked = n; return nil }),
			gallery.WithSpaceReserverGate(func() bool { return true }))
		Expect(err).ToNot(HaveOccurred())
		Expect(asked).To(Equal(int64(4096)))
	})

	It("does not count a file that is already on disk", func() {
		Expect(os.MkdirAll(filepath.Join(modelsPath, "m"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(modelsPath, "m", "w.bin"), make([]byte, 4096), 0o644)).To(Succeed())
		called := false
		_, err := gallery.InstallModel(context.Background(), state, "m", &cfg, nil, nil, false,
			gallery.WithSpaceReserver(func(context.Context, int64) error { called = true; return nil }))
		Expect(err).ToNot(HaveOccurred())
		Expect(called).To(BeFalse())
	})
})

var timeZero time.Time

func byteReader(b []byte) io.ReadSeeker { return bytes.NewReader(b) }

// limitError stands for the typed error of the storage reclaim.
type limitError struct{ category string }

func (e *limitError) Error() string { return "storage limit of " + e.category + " not met" }

var _ = Describe("InstallModel with a typed reserver error", func() {
	It("keeps the type and the words of the error", func() {
		modelsPath := GinkgoT().TempDir()
		state, err := system.GetSystemState(system.WithModelPath(modelsPath))
		Expect(err).ToNot(HaveOccurred())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "w.bin", timeZero, byteReader(make([]byte, 4096)))
		}))
		defer srv.Close()
		cfg := gallery.ModelConfig{Name: "m", Files: []gallery.File{{Filename: "m/w.bin", URI: srv.URL + "/w.bin"}}}

		_, err = gallery.InstallModel(context.Background(), state, "m", &cfg, nil, nil, false,
			gallery.WithSpaceReserver(func(context.Context, int64) error { return &limitError{category: "models"} }))
		var le *limitError
		Expect(errors.As(err, &le)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("storage limit of models"))
	})
})
