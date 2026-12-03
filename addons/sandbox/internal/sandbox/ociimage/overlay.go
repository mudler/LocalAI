package ociimage

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// OverlayPrefix marks a composite reference, "overlay:<base>|<custom>": the
// custom image with the guest agent, kernel and helpers of the base image. A
// custom image so keeps working with a newer release without a rebuild.
const OverlayPrefix = "overlay:"

// OverlayRef is the reference of custom under the release's base image.
func OverlayRef(base, custom string) string { return OverlayPrefix + base + "|" + custom }

// The paths that come from the base image.
const (
	kernelPath  = "boot/vmlinux"
	agentPath   = "sbin/sandbox-agent"
	usrAgent    = "usr/sbin/sandbox-agent"
	helpersPath = "usr/local/lib/localai"
)

// maxPasswdBytes bounds the /etc/passwd that is read into memory.
const maxPasswdBytes = 1 << 20

// resolveOverlay needs no network: the digest follows from the two digests in
// the references, so the cache is found when the registry is unreachable, and
// a new base or custom image gets a new entry.
func resolveOverlay(ctx context.Context, rest, arch string) (string, func() (v1.Image, error), error) {
	baseRef, customRef, ok := strings.Cut(rest, "|")
	if !ok {
		return "", nil, fmt.Errorf("ociimage: image %q is not %s<base>|<custom>", OverlayPrefix+rest, OverlayPrefix)
	}
	baseDigest, loadBase, err := resolveImage(ctx, baseRef, arch, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		return "", nil, err
	}
	// The custom image is pulled with no login, whatever the host has.
	customDigest, loadCustom, err := resolveImage(ctx, customRef, arch, remote.WithAuth(authn.Anonymous))
	if err != nil {
		return "", nil, err
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(baseDigest+"\n"+customDigest)))
	return digest, func() (v1.Image, error) {
		custom, err := loadCustom()
		if err != nil {
			return nil, publicError(err)
		}
		cfg, err := custom.ConfigFile()
		if err != nil {
			return nil, publicError(err)
		}
		if cfg.OS != "linux" || cfg.Architecture != arch {
			return nil, fmt.Errorf("the image is for %s/%s, this host needs linux/%s", cfg.OS, cfg.Architecture, arch)
		}
		base, err := loadBase()
		if err != nil {
			return nil, err
		}
		return overlay(base, custom), nil
	}, nil
}

// publicError explains a refused pull of the custom image.
func publicError(err error) error {
	var te *transport.Error
	if errors.As(err, &te) && (te.StatusCode == http.StatusUnauthorized || te.StatusCode == http.StatusForbidden) {
		return fmt.Errorf("the registry refused an anonymous pull; the image must be public: %w", err)
	}
	return err
}

// overlay is custom with the agent, kernel and helpers of base, as one layer
// that is made while it is read. mutate.AppendLayers cannot do this: an entry
// under sbin/ would turn the merged-/usr symlink into a folder, and a layer
// added that way could not remove the old helpers.
//
// The image has only Layers and ConfigFile (custom's): it has no manifest or
// digest of its own, because to know them it would have to be built.
func overlay(base, custom v1.Image) v1.Image { return overlayImage{base: base, custom: custom} }

var errNoManifest = errors.New("ociimage: an overlay image has no manifest or blobs")

type overlayImage struct{ base, custom v1.Image }

func (o overlayImage) Layers() ([]v1.Layer, error)         { return []v1.Layer{overlayLayer(o)}, nil }
func (o overlayImage) ConfigFile() (*v1.ConfigFile, error) { return o.custom.ConfigFile() }
func (overlayImage) MediaType() (types.MediaType, error)   { return types.OCIManifestSchema1, nil }
func (overlayImage) Size() (int64, error)                  { return 0, errNoManifest }
func (overlayImage) ConfigName() (v1.Hash, error)          { return v1.Hash{}, errNoManifest }
func (overlayImage) RawConfigFile() ([]byte, error)        { return nil, errNoManifest }
func (overlayImage) Digest() (v1.Hash, error)              { return v1.Hash{}, errNoManifest }
func (overlayImage) Manifest() (*v1.Manifest, error)       { return nil, errNoManifest }
func (overlayImage) RawManifest() ([]byte, error)          { return nil, errNoManifest }
func (overlayImage) LayerByDigest(v1.Hash) (v1.Layer, error) {
	return nil, errNoManifest
}
func (overlayImage) LayerByDiffID(v1.Hash) (v1.Layer, error) {
	return nil, errNoManifest
}

type overlayLayer struct{ base, custom v1.Image }

// Size is what a pull of both images reads, so progress has a total.
func (l overlayLayer) Size() (int64, error) {
	b, c := layerBytes(l.base), layerBytes(l.custom)
	if b == 0 || c == 0 {
		return 0, nil
	}
	return b + c, nil
}

func (overlayLayer) MediaType() (types.MediaType, error) { return types.OCIUncompressedLayer, nil }
func (overlayLayer) Digest() (v1.Hash, error)            { return v1.Hash{}, errNoManifest }
func (overlayLayer) DiffID() (v1.Hash, error)            { return v1.Hash{}, errNoManifest }
func (overlayLayer) Compressed() (io.ReadCloser, error)  { return nil, errNoManifest }

func (l overlayLayer) Uncompressed() (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := writeOverlay(tw, l.base, l.custom)
		// The trailer is written only for a whole tree. After an error the
		// writer is left open, so the stream does not look complete.
		if err == nil {
			err = tw.Close()
		}
		closeStream(pw, err)
	}()
	return pr, nil
}

// eachEntry calls fn for every entry of the flattened image, with the name
// (and the target of a hard link) checked and cleaned.
func eachEntry(img v1.Image, fn func(h *tar.Header, body io.Reader) error) error {
	rc := Extract(img)
	defer func() { _ = rc.Close() }()
	tr := tar.NewReader(rc)
	for {
		h, err := tr.Next()
		if err == io.EOF { //nolint:errorlint // a wrapped io.EOF is a failed read, not the end
			return drain(rc)
		}
		if err != nil {
			return err
		}
		if err := CheckEntryName(h.Name); err != nil {
			return err
		}
		h.Name = path.Clean(strings.TrimPrefix(h.Name, "./"))
		if h.Typeflag == tar.TypeLink {
			if err := CheckEntryName(h.Linkname); err != nil {
				return err
			}
			h.Linkname = path.Clean(strings.TrimPrefix(h.Linkname, "./"))
		}
		if err := fn(h, tr); err != nil {
			return err
		}
	}
}

func isHelper(name string) bool {
	return name == helpersPath || strings.HasPrefix(name, helpersPath+"/")
}

// replaced says whether the custom image's entry name gives way to the base.
func replaced(name string) bool {
	for _, p := range []string{kernelPath, agentPath, usrAgent} {
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return isHelper(name)
}

func writeEntry(tw *tar.Writer, h *tar.Header, body io.Reader) error {
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if h.Size > 0 {
		if _, err := io.CopyN(tw, body, h.Size); err != nil {
			return err
		}
	}
	return nil
}

// customTree is what the overlay needs to know about the custom image. Only a
// fixed set of names is kept, so a large image costs no memory.
type customTree struct {
	types  map[string]byte // entry type of the watched names that exist
	sbin   string          // the target of /sbin when it is a symlink
	passwd []byte
}

var watched = []string{
	"usr", "usr/sbin", "sbin", "boot", "usr/local", "usr/local/lib", helpersPath,
	"home/agent", "usr/bin/bash", "bin/bash",
}

func writeOverlay(tw *tar.Writer, base, custom v1.Image) error {
	tree, err := copyCustom(tw, custom)
	if err != nil {
		return publicError(err)
	}
	agentDest, err := tree.check()
	if err != nil {
		return err
	}
	return copyBase(tw, base, tree, agentDest)
}

// copyCustom writes the custom image without the paths that the base replaces.
func copyCustom(tw *tar.Writer, custom v1.Image) (customTree, error) {
	tree := customTree{types: map[string]byte{}}
	skippedLinks := map[string]bool{}
	err := eachEntry(custom, func(h *tar.Header, body io.Reader) error {
		if slices.Contains(watched, h.Name) {
			tree.types[h.Name] = h.Typeflag
			if h.Name == "sbin" && h.Typeflag == tar.TypeSymlink {
				tree.sbin = h.Linkname
			}
		}
		if replaced(h.Name) {
			return nil
		}
		// A hard link to a dropped entry has no target any more.
		if h.Typeflag == tar.TypeLink {
			target := strings.TrimPrefix(h.Linkname, "/")
			if replaced(target) || skippedLinks[target] {
				skippedLinks[h.Name] = true
				return nil
			}
		}
		if h.Name == "etc/passwd" && h.Typeflag == tar.TypeReg && h.Size <= maxPasswdBytes {
			b, err := io.ReadAll(body)
			if err != nil {
				return err
			}
			tree.passwd = b
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			_, err = tw.Write(b)
			return err
		}
		return writeEntry(tw, h, body)
	})
	return tree, err
}

// check tests the image requirements and returns where the agent goes.
func (t customTree) check() (string, error) {
	agent := false
	for line := range strings.Lines(string(t.passwd)) {
		f := strings.Split(strings.TrimRight(line, "\r\n"), ":")
		if len(f) == 7 && f[0] == "agent" && f[2] == "1000" && f[5] == "/home/agent" {
			agent = true
		}
	}
	if !agent {
		return "", errors.New(`the image has no user "agent" with uid 1000 and home /home/agent`)
	}
	if t.types["home/agent"] != tar.TypeDir {
		return "", errors.New("the image has no /home/agent folder")
	}
	isFile := func(name string) bool {
		typ, ok := t.types[name]
		return ok && typ != tar.TypeDir
	}
	if !isFile("usr/bin/bash") && !isFile("bin/bash") {
		return "", errors.New("the image has no bash")
	}
	agentDest := agentPath
	if t.types["sbin"] == tar.TypeSymlink && path.Clean(strings.TrimPrefix(t.sbin, "/")) == "usr/sbin" {
		agentDest = usrAgent
	}
	// A header for a symlink's name would replace the link, and one below it
	// would be written wherever the link points.
	needed := []string{helpersPath}
	for _, dest := range []string{agentDest, kernelPath, helpersPath} {
		for d := path.Dir(dest); d != "."; d = path.Dir(d) {
			needed = append(needed, d)
		}
	}
	for _, d := range needed {
		if typ, ok := t.types[d]; ok && typ != tar.TypeDir {
			return "", fmt.Errorf("the image has a link or a file at /%s, where a folder is needed", d)
		}
	}
	return agentDest, nil
}

// copyBase writes the agent, the kernel and the helpers of base.
func copyBase(tw *tar.Writer, base v1.Image, tree customTree, agentDest string) error {
	written := map[string]bool{}
	parents := func(name string) error {
		var missing []string
		for d := path.Dir(name); d != "."; d = path.Dir(d) {
			if tree.types[d] != tar.TypeDir && !written[d] {
				missing = append(missing, d)
			}
		}
		for _, d := range slices.Backward(missing) {
			written[d] = true
			if err := tw.WriteHeader(&tar.Header{Name: d + "/", Typeflag: tar.TypeDir, Mode: 0o755, Format: tar.FormatPAX}); err != nil {
				return err
			}
		}
		return nil
	}
	var haveAgent, haveKernel, haveHelpers bool
	var links []*tar.Header // written last, after their targets
	err := eachEntry(base, func(h *tar.Header, body io.Reader) error {
		switch {
		case h.Name == agentPath || h.Name == usrAgent:
			if h.Typeflag != tar.TypeReg || haveAgent {
				return nil
			}
			haveAgent = true
			h.Name = agentDest
		case h.Name == kernelPath:
			if h.Typeflag != tar.TypeReg {
				return nil
			}
			haveKernel = true
		case isHelper(h.Name):
			if h.Name != helpersPath {
				haveHelpers = true
			}
			if h.Typeflag == tar.TypeLink {
				links = append(links, h)
				return nil
			}
		default:
			return nil
		}
		if written[h.Name] { // already made as the parent of an earlier entry
			return nil
		}
		if err := parents(h.Name); err != nil {
			return err
		}
		written[h.Name] = true
		return writeEntry(tw, h, body)
	})
	if err != nil {
		return err
	}
	for _, need := range []struct {
		ok   bool
		path string
	}{{haveAgent, agentPath}, {haveKernel, kernelPath}, {haveHelpers, helpersPath}} {
		if !need.ok {
			return fmt.Errorf("the release's base image has no /%s", need.path)
		}
	}
	for _, h := range links {
		// A target outside what was copied would be a file of the custom image.
		if !isHelper(h.Linkname) || !written[h.Linkname] {
			return fmt.Errorf("the release's base image has no /%s", h.Linkname)
		}
		if err := parents(h.Name); err != nil {
			return err
		}
		written[h.Name] = true
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
	}
	return nil
}
