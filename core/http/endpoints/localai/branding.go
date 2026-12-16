package localai

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/xlog"
)

// brandingDirName is the subdirectory under DynamicConfigsDir that holds
// uploaded branding assets (logo, horizontal logo, favicon).
const brandingDirName = "branding"

// maxBrandingAssetBytes caps a single uploaded branding asset.
const maxBrandingAssetBytes = brandlayer.MaxAssetBytes

// brandingAssetKinds enumerates the asset slots an admin may override.
// The :kind path parameter must match one of these.
var brandingAssetKinds = map[string]struct{}{
	"logo":            {},
	"logo_horizontal": {},
	"favicon":         {},
}

// BrandingResponse is the JSON shape returned by GET /api/branding. It is
// intentionally narrow — no other settings leak through this public endpoint.
type BrandingResponse struct {
	InstanceName      string `json:"instance_name"`
	InstanceTagline   string `json:"instance_tagline"`
	LogoURL           string `json:"logo_url"`
	LogoHorizontalURL string `json:"logo_horizontal_url"`
	FaviconURL        string `json:"favicon_url"`
	DefaultLanguage   string `json:"default_language"`
	// The accent colours an add-on set, "" for the bundled theme.
	AccentLight string `json:"accent_light"`
	AccentDark  string `json:"accent_dark"`
}

func brandingResponse(appConfig *config.ApplicationConfig) BrandingResponse {
	b := appConfig.EffectiveBranding()
	return BrandingResponse{
		InstanceName:      b.InstanceName,
		InstanceTagline:   b.InstanceTagline,
		LogoURL:           b.LogoURL,
		LogoHorizontalURL: b.LogoHorizontalURL,
		FaviconURL:        b.FaviconURL,
		DefaultLanguage:   b.DefaultLanguage,
		AccentLight:       b.AccentLight,
		AccentDark:        b.AccentDark,
	}
}

// GetBrandingEndpoint exposes the public branding configuration. It is
// intentionally unauthenticated so the React login page (rendered before
// auth completes) can fetch the instance name and logo. Only branding fields
// are returned, never API keys or other settings. Each field is the
// administrator's value, else the add-on layer's, else the bundled one.
//
// @Summary Get instance branding
// @Description Returns the configured instance name, tagline, and asset URLs. Public — no authentication required.
// @Tags branding
// @Produce json
// @Success 200 {object} BrandingResponse
// @Router /api/branding [get]
func GetBrandingEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSON(http.StatusOK, brandingResponse(appConfig))
	}
}

// brandingDir resolves the directory that holds uploaded branding files,
// creating it on demand. Returns an error if DynamicConfigsDir is unset.
func brandingDir(appConfig *config.ApplicationConfig) (string, error) {
	if appConfig.DynamicConfigsDir == "" {
		return "", errors.New("DynamicConfigsDir is not set")
	}
	dir := filepath.Join(appConfig.DynamicConfigsDir, brandingDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	return dir, nil
}

// removeExistingBrandingFiles deletes any prior asset files for the given
// kind so a new upload doesn't leave a stale companion (e.g. logo.png and
// logo.svg sitting side-by-side). Errors other than "not exist" are
// returned so callers know a stale file is left behind.
func removeExistingBrandingFiles(dir, kind string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	prefix := kind + "."
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasPrefix(e.Name(), prefix) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// setBrandingFile updates appConfig.Branding for the given kind and writes
// the change to runtime_settings.json. A nil-string-pointer would erase the
// override; callers pass the new basename or "" to reset to default.
func setBrandingFile(appConfig *config.ApplicationConfig, kind, basename string) error {
	switch kind {
	case "logo":
		appConfig.Branding.LogoFile = basename
	case "logo_horizontal":
		appConfig.Branding.LogoHorizontalFile = basename
	case "favicon":
		appConfig.Branding.FaviconFile = basename
	default:
		return errors.New("unknown branding asset kind: " + kind)
	}

	settings, err := appConfig.ReadPersistedSettings()
	if err != nil {
		return err
	}
	switch kind {
	case "logo":
		settings.LogoFile = &basename
	case "logo_horizontal":
		settings.LogoHorizontalFile = &basename
	case "favicon":
		settings.FaviconFile = &basename
	}
	return appConfig.WritePersistedSettings(settings)
}

// UploadBrandingAssetEndpoint accepts a multipart "file" field and stores it
// as the override for the given asset kind. Admin-only.
//
// @Summary Upload a branding asset
// @Description Upload a custom logo, horizontal logo, or favicon. The file replaces any previous override for that kind.
// @Tags branding
// @Accept multipart/form-data
// @Produce json
// @Param kind path string true "Asset kind: logo, logo_horizontal, or favicon"
// @Param file formData file true "Image file (png, jpeg, svg, webp, ico — up to 5MiB)"
// @Success 200 {object} BrandingResponse
// @Failure 400 {object} map[string]string
// @Router /api/branding/asset/{kind} [post]
func UploadBrandingAssetEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		kind := c.Param("kind")
		if _, ok := brandingAssetKinds[kind]; !ok {
			return c.JSON(http.StatusBadRequest, map[string]string{
				"error": "invalid asset kind; expected one of logo, logo_horizontal, favicon",
			})
		}

		fileHeader, err := c.FormFile("file")
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "file is required"})
		}
		if fileHeader.Size > maxBrandingAssetBytes {
			return c.JSON(http.StatusRequestEntityTooLarge, map[string]string{
				"error": "file too large; max 5 MiB",
			})
		}

		ct := fileHeader.Header.Get("Content-Type")
		ext, ok := brandlayer.AssetMimeTypes[ct]
		if !ok {
			// Fall back to filename extension when the browser sent a generic
			// content-type (e.g. application/octet-stream for an .svg).
			ext = strings.ToLower(filepath.Ext(fileHeader.Filename))
			if !isAllowedBrandingExt(ext) {
				return c.JSON(http.StatusBadRequest, map[string]string{
					"error": "unsupported file type; expected png, jpeg, svg, webp, or ico",
				})
			}
		}

		src, err := fileHeader.Open()
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to open uploaded file"})
		}
		defer func() { _ = src.Close() }()

		data, err := io.ReadAll(io.LimitReader(src, maxBrandingAssetBytes+1))
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to read uploaded file"})
		}
		if len(data) > maxBrandingAssetBytes {
			return c.JSON(http.StatusRequestEntityTooLarge, map[string]string{
				"error": "file too large; max 5 MiB",
			})
		}

		dir, err := brandingDir(appConfig)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}

		if err := removeExistingBrandingFiles(dir, kind); err != nil {
			xlog.Warn("failed to clear previous branding asset", "kind", kind, "error", err)
		}

		basename := kind + ext
		dest := filepath.Join(dir, basename)
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{
				"error": "failed to save asset: " + err.Error(),
			})
		}

		if err := setBrandingFile(appConfig, kind, basename); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{
				"error": "asset saved but failed to persist setting: " + err.Error(),
			})
		}

		return c.JSON(http.StatusOK, brandingResponse(appConfig))
	}
}

// DeleteBrandingAssetEndpoint removes the override for the given asset kind
// and falls back to the bundled default. Admin-only.
//
// @Summary Reset a branding asset to default
// @Description Remove a custom branding asset; the UI falls back to the bundled LocalAI default.
// @Tags branding
// @Produce json
// @Param kind path string true "Asset kind: logo, logo_horizontal, or favicon"
// @Success 200 {object} BrandingResponse
// @Router /api/branding/asset/{kind} [delete]
func DeleteBrandingAssetEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		kind := c.Param("kind")
		if _, ok := brandingAssetKinds[kind]; !ok {
			return c.JSON(http.StatusBadRequest, map[string]string{
				"error": "invalid asset kind; expected one of logo, logo_horizontal, favicon",
			})
		}

		dir, err := brandingDir(appConfig)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}

		if err := removeExistingBrandingFiles(dir, kind); err != nil {
			xlog.Warn("failed to remove branding asset file(s)", "kind", kind, "error", err)
		}
		if err := setBrandingFile(appConfig, kind, ""); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{
				"error": "failed to clear branding setting: " + err.Error(),
			})
		}

		return c.JSON(http.StatusOK, brandingResponse(appConfig))
	}
}

// ServeBrandingAssetEndpoint streams the uploaded asset for the given kind,
// or 404 when no override is configured. Public — same accessibility as the
// bundled /static/* assets it replaces.
//
// @Summary Serve a custom branding asset
// @Description Serves the logo, horizontal logo, or favicon of the administrator, else of the add-on layer. 404 when neither is set.
// @Tags branding
// @Produce image/*
// @Param kind path string true "Asset kind: logo, logo_horizontal, or favicon"
// @Success 200
// @Failure 404
// @Router /branding/asset/{kind} [get]
func ServeBrandingAssetEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		kind := c.Param("kind")
		if _, ok := brandingAssetKinds[kind]; !ok {
			return c.NoContent(http.StatusNotFound)
		}

		var file string
		switch kind {
		case "logo":
			file = appConfig.Branding.LogoFile
		case "logo_horizontal":
			file = appConfig.Branding.LogoHorizontalFile
		case "favicon":
			file = appConfig.Branding.FaviconFile
		}
		if file == "" {
			return serveAddonAsset(c, appConfig, kind)
		}
		if appConfig.DynamicConfigsDir == "" {
			return c.NoContent(http.StatusNotFound)
		}

		// Prevent path traversal — the basename must be exactly what we
		// previously stored. Anything containing a separator is rejected.
		if strings.ContainsAny(file, "/\\") || file == "." || file == ".." {
			return c.NoContent(http.StatusNotFound)
		}

		path := filepath.Join(appConfig.DynamicConfigsDir, brandingDirName, file)
		setBrandingAssetHeaders(c, strings.EqualFold(filepath.Ext(file), ".svg"))
		return c.File(path)
	}
}

// serveAddonAsset serves an image of the add-on layer, from memory and with
// the headers of an upload. Its type was checked against its bytes.
func serveAddonAsset(c echo.Context, appConfig *config.ApplicationConfig, kind string) error {
	a, ok := appConfig.AddonBrandingLayer().Assets[kind]
	if !ok {
		return c.NoContent(http.StatusNotFound)
	}
	setBrandingAssetHeaders(c, a.ContentType == "image/svg+xml")
	// The URL names the version of the bytes it was built for. When this
	// instance holds other bytes (a frontend that has not yet seen the new
	// layer), a browser must not keep them under that URL.
	if staleAssetVersion(c.QueryParams()["v"], a.Version) {
		c.Response().Header().Set("Cache-Control", "no-store")
	}
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	return c.Blob(http.StatusOK, a.ContentType, a.Data)
}

// staleAssetVersion reports whether a ?v= value names an add-on version other
// than the one served. Values without the add-on prefix are not versions and
// never count, so a malformed or foreign value keeps the normal headers.
func staleAssetVersion(values []string, served string) bool {
	for _, v := range values {
		if x, ok := strings.CutPrefix(v, brandlayer.VersionPrefix); ok && x != served {
			return true
		}
	}
	return false
}

func setBrandingAssetHeaders(c echo.Context, svg bool) {
	c.Response().Header().Set("Cache-Control", "public, max-age=300")
	// SVG can carry <script> and event handlers that fire when the
	// asset is loaded as a top-level document (direct navigation or
	// <object>/<iframe> embed). Sandbox so a malicious SVG that slipped
	// past upload validation cannot execute.
	if svg {
		c.Response().Header().Set(
			"Content-Security-Policy",
			"default-src 'none'; style-src 'unsafe-inline'; sandbox",
		)
		c.Response().Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	}
}

// isAllowedBrandingExt reports whether ext (lowercase, with dot) is one of
// the file extensions the upload handler will accept.
func isAllowedBrandingExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".svg", ".webp", ".ico":
		return true
	}
	return false
}
