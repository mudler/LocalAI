// SPDX-License-Identifier: MIT
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	cliContext "github.com/mudler/LocalAI/core/cli/context"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/oci/cosignverify"
)

// AddonsExportCMD writes the signed bundle of one release of a library.
type AddonsExportCMD struct {
	AddonID  string `arg:"" name:"addon-id" help:"Add-on to export"`
	Source   string `required:"" help:"Id of the library source to export from (see local-ai library list)"`
	Version  string `required:"" help:"Version, or channel, of the add-on"`
	Platform string `required:"" help:"Platform of the host that will install the bundle, such as linux/amd64"`
	Out      string `required:"" type:"path" help:"Bundle file to write"`

	LibraryFlags `embed:""`

	output io.Writer
}

func (c *AddonsExportCMD) Run(_ *cliContext.Context) error {
	ctx := context.Background()
	targetOS, targetArch, ok := strings.Cut(c.Platform, "/")
	if !ok || targetOS == "" || targetArch == "" || strings.Contains(targetArch, "/") {
		return fmt.Errorf("--platform: %q is not <os>/<arch>", c.Platform)
	}
	store, err := c.open()
	if err != nil {
		return err
	}
	if _, err = store.Refresh(ctx, c.Source); err != nil {
		if errors.Is(err, catalog.ErrUnavailable) {
			return fmt.Errorf("no enabled add-on library %q; run `local-ai library list` to see them", c.Source)
		}
		return fmt.Errorf("library %q: %w", c.Source, err)
	}
	r, err := catalog.Catalog{Sources: store, TargetOS: targetOS, TargetArch: targetArch}.Resolve(ctx, c.Source, c.AddonID, c.Version)
	if err != nil {
		return fmt.Errorf("%s %s for %s in library %q: %w", c.AddonID, c.Version, c.Platform, c.Source, err)
	}
	// A bundle is trusted for its signature alone, so a release that no
	// install could verify is not exported.
	if !r.Policy.RequireSignature || !r.Policy.ValidForAddon() {
		return fmt.Errorf("library %q requires no signature that can verify an add-on, so it has nothing to put in a signed bundle", c.Source)
	}
	pin, err := catalog.Pin(ctx, r, nil)
	if err != nil {
		return err
	}
	verifier, err := cosignverify.NewVerifier(r.Policy.CosignPolicy(), nil, nil)
	if err != nil {
		return err
	}
	signature, err := verifier.ExportBundle(ctx, pin.ByDigest())
	if err != nil {
		return fmt.Errorf("reading the signature of %s: %w", pin.ByDigest(), err)
	}
	d := bundle.Descriptor{
		Format: bundle.Format, AddonID: r.ID, Version: r.Version, OS: targetOS, Arch: targetArch,
		Reference: r.Artifact, Digest: pin.Digest,
		Library: bundle.Library{ID: r.SourceID, URL: r.SourceURL, Channel: r.Channel, Issuer: r.Policy.Issuer,
			Identity: r.Policy.Identity, IdentityRegex: r.Policy.IdentityRegex, SourceRepository: r.Policy.SourceRepository},
	}
	if err = writeBundle(ctx, c.Out, d, bundle.Remote(pin.Ref.Context()), signature); err != nil {
		return err
	}
	w := c.output
	if w == nil {
		w = os.Stdout
	}
	_, _ = fmt.Fprintf(w, "add-on:   %s %s\nplatform: %s\ndigest:   %s\nlibrary:  %s\nwrote:    %s\n", d.AddonID, d.Version, c.Platform, d.Digest, d.Library.ID, c.Out)
	_, _ = fmt.Fprintln(w, "The signature is in the file and was not verified here. The host that installs it verifies it.")
	return nil
}

// writeBundle puts a complete bundle at path or nothing: it writes a file next
// to it, reads that back as an installer would, and renames it.
func writeBundle(ctx context.Context, path string, d bundle.Descriptor, content bundle.OCIContent, signature []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".bundle-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	if err = bundle.Write(ctx, f, d, content, signature); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = bundle.Open(f.Name(), 0, 0); err != nil {
		return fmt.Errorf("the bundle cannot be installed: %w", err)
	}
	// The file holds a published package and its public signature, no secret.
	if err = os.Chmod(f.Name(), 0o644); err != nil { // #nosec G302
		return err
	}
	return os.Rename(f.Name(), path)
}
