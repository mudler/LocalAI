package localai

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// DepthEndpoint is the LocalAI Depth endpoint exposing the full Depth Anything 3
// output (per-pixel metric depth + confidence + sky, camera pose, 3D point cloud
// and optional glb/COLMAP exports).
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

		dst, err := resolveDepthDst(appConfig.GeneratedContentDir, input.Dst, len(input.Exports) > 0)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}

		req := &proto.DepthRequest{
			Src:               image,
			Dst:               dst,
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
			Width:       res.GetWidth(),
			Height:      res.GetHeight(),
			Depth:       res.GetDepth(),
			Confidence:  res.GetConfidence(),
			Sky:         res.GetSky(),
			Extrinsics:  res.GetExtrinsics(),
			Intrinsics:  res.GetIntrinsics(),
			NumPoints:   res.GetNumPoints(),
			Points:      res.GetPoints(),
			ExportPaths: res.GetExportPaths(),
			IsMetric:    res.GetIsMetric(),
		}
		if len(res.GetPointColors()) > 0 {
			response.PointColors = base64.StdEncoding.EncodeToString(res.GetPointColors())
		}

		return c.JSON(200, response)
	}
}

// depthExportSubdir is the directory, under the generated content directory,
// that holds every depth export. The caller's "dst" is confined to it.
const depthExportSubdir = "depth"

// resolveDepthDst turns the caller supplied export directory into an absolute
// path that is guaranteed to lie under <generatedDir>/depth, or returns an
// error. The result is what the backend receives: the backend creates
// directories and fixed-name files there, so nothing the caller sends may
// reach it unchecked.
//
// A relative dst is read relative to the export root; an absolute dst is
// accepted only when it is already inside the root. The check runs on the
// cleaned path and again after resolving symlinks, so neither ".." nor a link
// planted inside the root leads out of it. An empty dst gets a fresh unique
// directory when exports are requested (they need somewhere to go) and stays
// empty otherwise.
func resolveDepthDst(generatedDir, dst string, needsDir bool) (string, error) {
	if strings.ContainsRune(dst, 0) {
		return "", errors.New("invalid dst")
	}
	if generatedDir == "" {
		if dst == "" && !needsDir {
			return "", nil
		}
		return "", errors.New("dst is not available: no output directory is configured")
	}

	rootAbs, err := filepath.Abs(filepath.Join(generatedDir, depthExportSubdir))
	if err != nil {
		return "", errors.New("invalid output directory")
	}
	if err := os.MkdirAll(rootAbs, 0o750); err != nil {
		return "", errors.New("output directory is not usable")
	}
	root, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", errors.New("output directory is not usable")
	}

	if dst == "" {
		if !needsDir {
			return "", nil
		}
		d, err := os.MkdirTemp(root, "export-*")
		if err != nil {
			return "", errors.New("could not create an export directory")
		}
		return d, nil
	}

	p := dst
	if !filepath.IsAbs(p) {
		p = filepath.Join(rootAbs, p)
	}
	p = filepath.Clean(p)
	// An absolute dst may name the root through its symlinked or its real path.
	if !depthPathWithin(p, rootAbs) && !depthPathWithin(p, root) {
		return "", errors.New("dst must be inside the depth output directory")
	}

	resolved, err := evalExistingPrefix(p)
	if err != nil || !depthPathWithin(resolved, root) {
		return "", errors.New("dst must be inside the depth output directory")
	}
	return resolved, nil
}

// depthPathWithin reports whether p, already cleaned, is root or below it.
func depthPathWithin(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// evalExistingPrefix resolves symlinks in p when p may not exist yet: the
// longest existing prefix is resolved and the missing tail is appended. A
// symlink that cannot be resolved (dangling or looping) is an error, since a
// later write would follow it to an unchecked place.
func evalExistingPrefix(p string) (string, error) {
	var tail []string
	cur := p
	for {
		if _, err := os.Lstat(cur); err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", fmt.Errorf("cannot resolve %q: %w", cur, err)
			}
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", errors.New("no existing parent")
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
