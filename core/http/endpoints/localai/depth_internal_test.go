// SPDX-License-Identifier: MIT
package localai

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	grpcPkg "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ggrpc "google.golang.org/grpc"
)

// depthEndpointBackend writes exports the way depth-anything-cpp does.
type depthEndpointBackend struct {
	grpcPkg.Backend
	seen    *pb.DepthRequest
	outside string
	noFiles bool
}

func (*depthEndpointBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (*depthEndpointBackend) IsBusy() bool                              { return false }

func (b *depthEndpointBackend) Depth(_ context.Context, request *pb.DepthRequest, _ ...ggrpc.CallOption) (*pb.DepthResponse, error) {
	b.seen = request
	if b.outside != "" {
		return &pb.DepthResponse{ExportPaths: []string{b.outside}}, nil
	}
	if b.noFiles {
		return &pb.DepthResponse{Width: 1, Height: 1}, nil
	}
	var paths []string
	for _, export := range request.Exports {
		var path string
		switch export {
		case "glb":
			path = filepath.Join(request.Dst, "pointcloud.glb")
			if err := os.WriteFile(path, []byte("glTF"), 0o600); err != nil {
				return nil, err
			}
		case "colmap":
			path = filepath.Join(request.Dst, "colmap")
			if err := os.MkdirAll(path, 0o750); err != nil {
				return nil, err
			}
			for _, name := range []string{"cameras.bin", "images.bin", "points3D.bin"} {
				if err := os.WriteFile(filepath.Join(path, name), []byte(name), 0o600); err != nil {
					return nil, err
				}
			}
		default:
			return nil, errors.New("unknown export")
		}
		paths = append(paths, path)
	}
	return &pb.DepthResponse{Width: 1, Height: 1, ExportPaths: paths}, nil
}

var _ = Describe("Depth exports over HTTP", func() {
	var (
		fixture   *depthEndpointBackend
		appConfig *config.ApplicationConfig
		content   string
	)

	BeforeEach(func() {
		state := &system.SystemState{}
		appConfig = config.NewApplicationConfig(config.WithSystemState(state))
		content = GinkgoT().TempDir()
		appConfig.GeneratedContentDir = content
		fixture = &depthEndpointBackend{}
	})

	call := func(ctx context.Context, body string) (*httptest.ResponseRecorder, error) {
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://depth", fixture), nil
		})
		cfg := &config.ModelConfig{Backend: "depth-anything-cpp", Name: "depth"}
		cfg.SetDefaults()
		cfg.Model = "depth.gguf"
		request := &schema.DepthRequest{}
		Expect(json.Unmarshal([]byte(body), request)).To(Succeed())
		recorder := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "http://localai.test/v1/depth", nil).WithContext(ctx), recorder)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, request)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		return recorder, DepthEndpoint(nil, loader, appConfig)(c)
	}

	exportURLs := func(recorder *httptest.ResponseRecorder) []string {
		var response map[string]any
		Expect(json.Unmarshal(recorder.Body.Bytes(), &response)).To(Succeed())
		Expect(response).NotTo(HaveKey("export_paths"))
		var urls []string
		list, _ := response["export_urls"].([]any)
		for _, u := range list {
			urls = append(urls, u.(string))
		}
		return urls
	}

	image := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("image"))
	body := func(extra string) string {
		return `{"model":"depth","image":"` + image + `"` + extra + `}`
	}
	zipNames := func(data []byte) []string {
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, f := range archive.File {
			names = append(names, f.Name)
		}
		return names
	}

	It("ignores a dst from the client and answers with URLs to its own directory", func() {
		target := filepath.Join(GinkgoT().TempDir(), "client-chosen")
		recorder, err := call(context.Background(), body(`,"dst":"`+target+`","exports":["glb","colmap"]`))
		Expect(err).NotTo(HaveOccurred())
		Expect(target).NotTo(BeAnExistingFile())
		Expect(filepath.Dir(fixture.seen.Dst)).To(Equal(filepath.Join(content, "3d")))

		base := "http://localai.test/generated-3d/" + filepath.Base(fixture.seen.Dst)
		Expect(exportURLs(recorder)).To(Equal([]string{base + "/pointcloud.glb", base + "/colmap.zip"}))
		Expect(filepath.Join(fixture.seen.Dst, "pointcloud.glb")).To(BeAnExistingFile())
		Expect(filepath.Join(fixture.seen.Dst, "colmap")).NotTo(BeAnExistingFile())
		data, err := os.ReadFile(filepath.Join(fixture.seen.Dst, "colmap.zip"))
		Expect(err).NotTo(HaveOccurred())
		Expect(zipNames(data)).To(ConsistOf("cameras.bin", "images.bin", "points3D.bin"))
	})

	It("uses a different directory for each request", func() {
		_, err := call(context.Background(), body(`,"exports":["glb"]`))
		Expect(err).NotTo(HaveOccurred())
		first := fixture.seen.Dst
		_, err = call(context.Background(), body(`,"exports":["glb"]`))
		Expect(err).NotTo(HaveOccurred())
		Expect(fixture.seen.Dst).NotTo(Equal(first))
	})

	It("gives the backend no directory when nothing is exported", func() {
		recorder, err := call(context.Background(), body(`,"dst":"/somewhere"`))
		Expect(err).NotTo(HaveOccurred())
		Expect(fixture.seen.Dst).To(BeEmpty())
		Expect(exportURLs(recorder)).To(BeEmpty())
	})

	It("answers inline and keeps no file when content may not be stored", func() {
		ctx := privacy.WithLevel(context.Background(), privacy.ZeroRetention)
		recorder, err := call(ctx, body(`,"exports":["glb","colmap"]`))
		Expect(err).NotTo(HaveOccurred())

		urls := exportURLs(recorder)
		Expect(urls).To(HaveLen(2))
		Expect(urls[0]).To(Equal("data:model/gltf-binary;base64," + base64.StdEncoding.EncodeToString([]byte("glTF"))))
		Expect(urls[1]).To(HavePrefix("data:application/zip;base64,"))
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(urls[1], "data:application/zip;base64,"))
		Expect(err).NotTo(HaveOccurred())
		Expect(zipNames(data)).To(HaveLen(3))
		Expect(fixture.seen.Dst).NotTo(HavePrefix(content))
		Expect(fixture.seen.Dst).NotTo(BeAnExistingFile())
		Expect(filepath.Glob(filepath.Join(content, "*", "*"))).To(BeEmpty())
	})

	It("refuses exports without a generated content directory", func() {
		appConfig.GeneratedContentDir = ""
		_, err := call(context.Background(), body(`,"exports":["glb"]`))
		var httpError *echo.HTTPError
		Expect(errors.As(err, &httpError)).To(BeTrue())
		Expect(httpError.Code).To(Equal(http.StatusBadRequest))
		Expect(fixture.seen).To(BeNil())
	})

	It("leaves no directory when the backend exports nothing", func() {
		fixture.noFiles = true
		recorder, err := call(context.Background(), body(`,"exports":["glb"]`))
		Expect(err).NotTo(HaveOccurred())
		Expect(exportURLs(recorder)).To(BeEmpty())
		Expect(filepath.Glob(filepath.Join(content, "3d", "*"))).To(BeEmpty())
	})

	It("fails, and leaves no directory, when the backend reports a path outside it", func() {
		fixture.outside = filepath.Join(content, "other.glb")
		_, err := call(context.Background(), body(`,"exports":["glb"]`))
		Expect(err).To(HaveOccurred())
		Expect(filepath.Glob(filepath.Join(content, "3d", "*"))).To(BeEmpty())
	})
})
