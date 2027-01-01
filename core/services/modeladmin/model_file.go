package modeladmin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudler/LocalAI/internal"
	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/utils"
)

// Limits of InstallModelFile.
const (
	// DefaultModelFileMaxBytes is the size cap when the request sets none.
	// It is sized for adapters and small auxiliary weights, not for a base
	// model (use import_model_uri or the gallery for those).
	DefaultModelFileMaxBytes int64 = 2 << 30
	// MaxModelFileMaxBytes is the largest cap a request may ask for.
	MaxModelFileMaxBytes int64 = 8 << 30

	modelFileProbeTimeout = 30 * time.Second
)

// allowedModelFileExts are the file types InstallModelFile writes: weights
// only. A configuration (.yaml, .yml, .json), a template or a script must not
// arrive through this path, because LocalAI reads such files from the models
// directory as instructions.
var allowedModelFileExts = map[string]struct{}{
	".safetensors": {},
	".gguf":        {},
	".bin":         {},
	".pt":          {},
	".pth":         {},
	".ckpt":        {},
	".onnx":        {},
}

// AllowedModelFileExtensions lists the extensions InstallModelFile accepts,
// for error messages and documentation.
func AllowedModelFileExtensions() []string {
	return []string{".safetensors", ".gguf", ".bin", ".pt", ".pth", ".ckpt", ".onnx"}
}

// Typed errors of InstallModelFile. HTTP handlers map them to status codes.
var (
	// ErrModelFileInvalid is returned for a bad uri, path, digest or cap.
	ErrModelFileInvalid = errors.New("invalid model file request")
	// ErrModelFileExists is returned when the target exists and overwrite is off.
	ErrModelFileExists = errors.New("model file already exists")
	// ErrModelFileTooLarge is returned when the file is larger than the cap.
	ErrModelFileTooLarge = errors.New("model file is larger than the size cap")
)

func invalidModelFile(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrModelFileInvalid, fmt.Sprintf(format, args...))
}

// ModelFileRequest asks for one file to be fetched into the models directory.
type ModelFileRequest struct {
	// URI is an https URL (a Hugging Face resolve URL is one).
	URI string
	// Path is the target, relative to the models directory.
	Path string
	// SHA256 is the expected hex digest. Optional; checked when set.
	SHA256 string
	// MaxBytes caps the size. Zero means DefaultModelFileMaxBytes.
	MaxBytes int64
	// Overwrite lets the call replace an existing file.
	Overwrite bool
}

// ModelFileResult describes the file that was written.
type ModelFileResult struct {
	// Path is the target relative to the models directory, slash separated.
	Path   string
	Bytes  int64
	SHA256 string
}

// ModelFileFetcher holds the two network steps of InstallModelFile so a test
// can replace them. The zero value uses the real ones.
type ModelFileFetcher struct {
	// Probe checks the URL and returns the URL to download (after redirects)
	// and the size of the file. It must refuse hosts that are not public.
	Probe func(ctx context.Context, rawURL string) (finalURL string, size int64, err error)
	// Fetch downloads uri to dest and checks sha when it is not empty.
	Fetch func(ctx context.Context, uri, dest, sha string) error
}

// ValidateModelFileRequest checks what needs no disk or network: the scheme
// of the URI, the shape of the target path, the digest and the size cap. It
// returns the cleaned relative path and the cap in force.
func ValidateModelFileRequest(req ModelFileRequest) (relPath string, maxBytes int64, err error) {
	u, perr := url.Parse(strings.TrimSpace(req.URI))
	if perr != nil || req.URI == "" {
		return "", 0, invalidModelFile("uri is required and must be a valid https URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", 0, invalidModelFile("uri must use https, got %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", 0, invalidModelFile("uri has no host")
	}
	if u.User != nil {
		return "", 0, invalidModelFile("uri must not carry credentials")
	}

	relPath, err = cleanModelFilePath(req.Path)
	if err != nil {
		return "", 0, err
	}

	if sha := req.SHA256; sha != "" {
		if len(sha) != 64 || strings.Trim(strings.ToLower(sha), "0123456789abcdef") != "" {
			return "", 0, invalidModelFile("sha256 must be 64 hex characters")
		}
	}

	maxBytes = req.MaxBytes
	switch {
	case maxBytes < 0:
		return "", 0, invalidModelFile("max_bytes must not be negative")
	case maxBytes == 0:
		maxBytes = DefaultModelFileMaxBytes
	case maxBytes > MaxModelFileMaxBytes:
		return "", 0, invalidModelFile("max_bytes must be at most %d", MaxModelFileMaxBytes)
	}
	return relPath, maxBytes, nil
}

func cleanModelFilePath(p string) (string, error) {
	clean, err := cleanModelRelPath(p)
	if err != nil {
		return "", err
	}
	if _, ok := allowedModelFileExts[strings.ToLower(filepath.Ext(clean))]; !ok {
		return "", invalidModelFile("path must end in one of %s; configuration files are not installed this way",
			strings.Join(AllowedModelFileExtensions(), ", "))
	}
	return clean, nil
}

// cleanModelRelPath checks the shape of a caller's path under the models
// directory and returns it slash separated. Installing and listing share it,
// so both confine a path the same way.
func cleanModelRelPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", invalidModelFile("path is required")
	}
	if strings.ContainsRune(p, 0) {
		return "", invalidModelFile("path contains a NUL byte")
	}
	slashed := strings.ReplaceAll(p, "\\", "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(p) || filepath.VolumeName(p) != "" {
		return "", invalidModelFile("path must be relative to the models directory, not absolute")
	}
	segments := strings.Split(slashed, "/")
	for _, seg := range segments {
		switch {
		case seg == "..":
			return "", invalidModelFile("path must not contain ..")
		case strings.HasPrefix(seg, "."):
			// Hidden names include ".", the temporary and partial files of
			// the downloader and dotfiles.
			return "", invalidModelFile("path segments must not start with a dot")
		}
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(slashed)))
	if clean == "" || clean == "." {
		return "", invalidModelFile("path is required")
	}
	return clean, nil
}

// InstallModelFile fetches one file into the models directory. It refuses
// anything but an https source on a public host, a target outside the models
// directory (also through a symbolic link), a target that is not a weight
// file, a file larger than the cap and an existing target unless
// req.Overwrite is set. The download itself is the shared downloader of the
// gallery, so resume, the .partial file and the digest check behave the same.
func InstallModelFile(ctx context.Context, modelsPath string, req ModelFileRequest, f ModelFileFetcher) (*ModelFileResult, error) {
	if modelsPath == "" {
		return nil, errors.New("models path is not configured")
	}
	relPath, maxBytes, err := ValidateModelFileRequest(req)
	if err != nil {
		return nil, err
	}
	if f.Probe == nil {
		f.Probe = probeModelFile
	}
	if f.Fetch == nil {
		f.Fetch = fetchModelFile
	}

	if err := utils.VerifyPath(relPath, modelsPath); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPathNotTrusted, err)
	}
	dest := filepath.Join(modelsPath, filepath.FromSlash(relPath))

	if fi, statErr := os.Lstat(dest); statErr == nil {
		if fi.IsDir() {
			return nil, invalidModelFile("%s is a directory", relPath)
		}
		if !req.Overwrite {
			return nil, fmt.Errorf("%w: %s (set overwrite to replace it)", ErrModelFileExists, relPath)
		}
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("check target: %w", statErr)
	}

	finalURL, size, err := f.Probe(ctx, req.URI)
	if err != nil {
		return nil, err
	}
	if size > maxBytes {
		return nil, fmt.Errorf("%w: the source is %d bytes, the cap is %d", ErrModelFileTooLarge, size, maxBytes)
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0750); err != nil {
		return nil, fmt.Errorf("create target directory: %w", err)
	}
	// A symbolic link inside the models directory may point anywhere. Check
	// the real location of the directory before writing into it.
	realBase, err := filepath.EvalSymlinks(modelsPath)
	if err != nil {
		return nil, fmt.Errorf("resolve models path: %w", err)
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil {
		return nil, fmt.Errorf("resolve target directory: %w", err)
	}
	if realDir != realBase {
		if err := utils.VerifyResolvedPath(filepath.Join(realDir, filepath.Base(dest)), realBase); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrPathNotTrusted, err)
		}
	}

	if req.Overwrite {
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove existing file: %w", err)
		}
	}

	if err := f.Fetch(ctx, finalURL, dest, strings.ToLower(req.SHA256)); err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}

	// The probe size can be wrong or missing for a server that lies; the
	// size on disk is the truth.
	fi, err := os.Stat(dest)
	if err != nil {
		return nil, fmt.Errorf("check downloaded file: %w", err)
	}
	if fi.Size() > maxBytes {
		_ = os.Remove(dest)
		return nil, fmt.Errorf("%w: the file is %d bytes, the cap is %d", ErrModelFileTooLarge, fi.Size(), maxBytes)
	}
	sum, err := downloader.CalculateSHA(dest)
	if err != nil {
		return nil, fmt.Errorf("digest of downloaded file: %w", err)
	}
	return &ModelFileResult{Path: relPath, Bytes: fi.Size(), SHA256: sum}, nil
}

// probeModelFile sends a HEAD request through a client that dials only public
// addresses and validates every redirect hop. It returns the final URL and the
// advertised size. A server that sends no size is refused: the cap could not
// be checked before the download.
func probeModelFile(ctx context.Context, rawURL string) (string, int64, error) {
	if err := httpclient.ValidateExternalURL(rawURL); err != nil {
		return "", 0, invalidModelFile("uri is not allowed: %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, modelFileProbeTimeout)
	defer cancel()
	client := httpclient.New(httpclient.WithExternalOnly(), httpclient.WithFollowRedirects())
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return "", 0, invalidModelFile("uri is not valid: %v", err)
	}
	req.Header.Set("User-Agent", internal.UserAgent())
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("check source: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", 0, fmt.Errorf("check source: HEAD %s answered %d", resp.Request.URL.Host, resp.StatusCode)
	}
	if !strings.EqualFold(resp.Request.URL.Scheme, "https") {
		return "", 0, invalidModelFile("the source redirects to a non-https URL")
	}
	if resp.ContentLength < 0 {
		return "", 0, invalidModelFile("the source does not report a size, so the size cap cannot be checked")
	}
	return resp.Request.URL.String(), resp.ContentLength, nil
}

func fetchModelFile(ctx context.Context, uri, dest, sha string) error {
	return downloader.URI(uri).DownloadFileWithContext(ctx, dest, sha, 1, 1, nil)
}
