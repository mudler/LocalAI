package localai

import (
	"archive/zip"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// DepthEndpoint is the LocalAI Depth endpoint exposing the full Depth Anything 3
// output (per-pixel metric depth + confidence + sky, camera pose, 3D point cloud
// and optional glb/COLMAP exports).
// Each requested export comes back as a URL under /generated-3d (a COLMAP
// export is one zip). A request that may not keep content gets data URIs and
// leaves no file behind.
// @Summary Estimates per-pixel depth (and optionally pose/points) from an image.
// @Tags depth
// @Param request body schema.DepthRequest true "query params"
// @Success 200 {object} schema.DepthResponse "Response"
// @Router /v1/depth [post]
func DepthEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {

		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.DepthRequest)
		if !ok || input.Model == "" {
			return echo.ErrBadRequest
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return echo.ErrBadRequest
		}

		xlog.Debug("Depth", "image", input.Image, "backend", cfg.Backend)

		image, err := decodeImageInput(input.Image)
		if err != nil {
			return err
		}

		// Default to returning everything the model can produce when the
		// caller hasn't asked for any specific subset, so a bare request is
		// still useful.
		includeDepth := input.IncludeDepth
		includeConfidence := input.IncludeConfidence
		includePose := input.IncludePose
		includeSky := input.IncludeSky
		includePoints := input.IncludePoints
		if !includeDepth && !includeConfidence && !includePose && !includeSky && !includePoints {
			includeDepth = true
			includeConfidence = true
			includePose = true
			includeSky = true
		}

		// The backend creates directories and files in Dst, so the server
		// always chooses it and the client has no say.
		exportDir := ""
		keepExports := false
		inline := !privacy.Allows(c.Request().Context(), privacy.StoreContent)
		if len(input.Exports) > 0 {
			if appConfig.GeneratedContentDir == "" {
				return echo.NewHTTPError(http.StatusBadRequest, "exports are not available: no generated content directory is configured")
			}
			exportDir, err = newDepthExportDir(appConfig.GeneratedContentDir, inline)
			if err != nil {
				return err
			}
			defer func() {
				if !keepExports {
					_ = os.RemoveAll(exportDir)
				}
			}()
		}

		req := &proto.DepthRequest{
			Src:               image,
			Dst:               exportDir,
			IncludeDepth:      includeDepth,
			IncludeConfidence: includeConfidence,
			IncludePose:       includePose,
			IncludeSky:        includeSky,
			IncludePoints:     includePoints,
			PointsConfThresh:  input.PointsConfThresh,
			Exports:           input.Exports,
		}

		res, err := backend.Depth(c.Request().Context(), req, ml, appConfig, *cfg)
		if err != nil {
			return mapBackendError(err)
		}

		response := schema.DepthResponse{
			Width:      res.GetWidth(),
			Height:     res.GetHeight(),
			Depth:      res.GetDepth(),
			Confidence: res.GetConfidence(),
			Sky:        res.GetSky(),
			Extrinsics: res.GetExtrinsics(),
			Intrinsics: res.GetIntrinsics(),
			NumPoints:  res.GetNumPoints(),
			Points:     res.GetPoints(),
			IsMetric:   res.GetIsMetric(),
		}
		if exportDir != "" {
			response.ExportURLs, err = depthExportURLs(middleware.BaseURL(c), exportDir, res.GetExportPaths(), inline)
			if err != nil {
				return err
			}
			keepExports = !inline && len(response.ExportURLs) > 0
		}
		if len(res.GetPointColors()) > 0 {
			response.PointColors = base64.StdEncoding.EncodeToString(res.GetPointColors())
		}

		return c.JSON(200, response)
	}
}

// newDepthExportDir makes a fresh directory for the exports of one request.
// It is below the directory served as /generated-3d, or in the system temporary
// directory when the answer goes inline and nothing may stay there. The path is
// absolute because the backend does not share the working directory of the
// server and refuses a relative one.
func newDepthExportDir(generatedContentDir string, inline bool) (string, error) {
	parent := ""
	if !inline {
		var err error
		parent, err = filepath.Abs(filepath.Join(generatedContentDir, "3d"))
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(parent, 0o750); err != nil {
			return "", err
		}
	}
	return os.MkdirTemp(parent, "depth-*")
}

// depthExportURLs turns the paths the backend wrote below dir into what the
// client can fetch. A directory export (COLMAP) becomes one zip.
func depthExportURLs(baseURL, dir string, paths []string, inline bool) ([]string, error) {
	urls := make([]string, 0, len(paths))
	for _, p := range paths {
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("depth backend reported an export outside its export directory")
		}
		info, err := os.Lstat(p)
		if err != nil {
			return nil, fmt.Errorf("depth export %q was not written: %w", rel, err)
		}
		contentType := "model/gltf-binary"
		if info.IsDir() {
			contentType = "application/zip"
			if err := zipDirectory(p, p+".zip"); err != nil {
				return nil, fmt.Errorf("packing depth export %q: %w", rel, err)
			}
			if err := os.RemoveAll(p); err != nil {
				return nil, err
			}
			p, rel = p+".zip", rel+".zip"
		}
		if inline {
			data, err := os.ReadFile(p) // #nosec G304 -- p is checked to be inside the directory the server made
			if err != nil {
				return nil, err
			}
			urls = append(urls, "data:"+contentType+";base64,"+base64.StdEncoding.EncodeToString(data))
			continue
		}
		u, err := url.JoinPath(baseURL, "generated-3d", filepath.Base(dir), filepath.ToSlash(rel))
		if err != nil {
			return nil, err
		}
		urls = append(urls, u)
	}
	return urls, nil
}

// zipDirectory writes the regular files of dir into a new zip archive at dst.
// Links are left out, so the archive holds nothing from outside dir.
func zipDirectory(dir, dst string) (retErr error) {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- dst is inside the directory the server made
	if err != nil {
		return err
	}
	defer func() {
		if err := out.Close(); err != nil && retErr == nil {
			retErr = err
		}
	}()
	archive := zip.NewWriter(out)
	root := os.DirFS(dir)
	err = fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		in, err := root.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		w, err := archive.Create(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		return err
	})
	if err != nil {
		return err
	}
	return archive.Close()
}
