// SPDX-License-Identifier: MIT
package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/internal/strictjson"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const (
	maxAddonPreinstallBytes   = 64 * 1024
	maxAddonPreinstallEntries = 32
)

// AddonPreinstall is the deployment file that names the add-ons LocalAI
// installs at start from signed bundle files. The zero value lists none.
type AddonPreinstall struct {
	SchemaVersion int
	TrustedRoot   string
	Addons        []AddonPreinstallEntry
}

// AddonPreinstallEntry is one add-on of the preinstall file.
type AddonPreinstallEntry struct {
	ID       string
	Bundle   string
	Required bool
	// LibrarySourcesDigest authorizes fixed declarations in this signed OCI root only.
	LibrarySourcesDigest string
	// CredentialHosts are normalised host or host:port names.
	CredentialHosts []string
	Library         AddonPreinstallLibrary
}

// AddonPreinstallLibrary is the library an entry belongs to. Its signer is the
// one the bundle must satisfy.
type AddonPreinstallLibrary struct {
	ID, URL, Channel, Issuer, Identity, IdentityRegex, SourceRepository string
}

// SignerPolicy is the single policy used to verify a seed and bind its grants.
func (l AddonPreinstallLibrary) SignerPolicy() catalog.VerificationPolicy {
	return catalog.VerificationPolicy{RequireSignature: true, Issuer: l.Issuer, Identity: l.Identity, IdentityRegex: l.IdentityRegex, SourceRepository: l.SourceRepository}
}

var preinstallDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var preinstallSourceID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// ResolveAddonPreinstall reads the preinstall file once, at startup. An empty
// path means there is none. Anything it does not understand is an error: a
// misspelled field must not silently change what a deployment installs.
func ResolveAddonPreinstall(path string) (AddonPreinstall, error) {
	if path == "" {
		return AddonPreinstall{}, nil
	}
	out, err := loadAddonPreinstall(path)
	if err != nil {
		return AddonPreinstall{}, fmt.Errorf("addon preinstall file: %w", err)
	}
	return out, nil
}

func loadAddonPreinstall(path string) (AddonPreinstall, error) {
	var out AddonPreinstall
	if !filepath.IsAbs(path) {
		return out, fmt.Errorf("the path must be absolute")
	}
	// Stat first: opening a FIFO would block the start.
	info, err := os.Stat(path)
	if err != nil {
		return out, fmt.Errorf("stat: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxAddonPreinstallBytes {
		return out, fmt.Errorf("it must be a regular file of at most 64 KiB")
	}
	// #nosec G304 -- only the administrator selects this startup path; type and size are checked.
	f, err := os.Open(path)
	if err != nil {
		return out, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxAddonPreinstallBytes+1))
	if err != nil || len(data) > maxAddonPreinstallBytes {
		return out, fmt.Errorf("it cannot be read, or exceeds 64 KiB")
	}
	return parseAddonPreinstall(data)
}

// preinstallField decodes an optional field; an absent one keeps the zero value.
func preinstallField(o map[string]json.RawMessage, name string, into any) error {
	raw, ok := o[name]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("field %q: %w", name, err)
	}
	return nil
}

func parseAddonPreinstall(data []byte) (AddonPreinstall, error) {
	var out AddonPreinstall
	o, err := strictjson.Object(data, "schemaVersion", "trustedRoot", "addons")
	if err != nil {
		return out, err
	}
	var entries []json.RawMessage
	for name, into := range map[string]any{"schemaVersion": &out.SchemaVersion, "trustedRoot": &out.TrustedRoot, "addons": &entries} {
		if err := preinstallField(o, name, into); err != nil {
			return AddonPreinstall{}, err
		}
	}
	if out.SchemaVersion != 1 {
		return AddonPreinstall{}, fmt.Errorf("schemaVersion must be 1")
	}
	// Required: the public trust root is fetched over the network, and the
	// preinstall must work without one.
	if !filepath.IsAbs(out.TrustedRoot) {
		return AddonPreinstall{}, fmt.Errorf("trustedRoot must be an absolute path")
	}
	if len(entries) > maxAddonPreinstallEntries {
		return AddonPreinstall{}, fmt.Errorf("more than %d add-ons", maxAddonPreinstallEntries)
	}
	seen := map[string]bool{}
	libraries := map[string]AddonPreinstallLibrary{}
	for n, raw := range entries {
		e, err := parseAddonPreinstallEntry(raw)
		if err != nil {
			return AddonPreinstall{}, fmt.Errorf("addons[%d]: %w", n, err)
		}
		if seen[e.ID] {
			return AddonPreinstall{}, fmt.Errorf("add-on %q is listed twice", e.ID)
		}
		seen[e.ID] = true
		// Channels may differ between add-ons of one library; its address and
		// signer may not.
		l := e.Library
		l.Channel = ""
		if have, ok := libraries[l.ID]; ok && have != l {
			return AddonPreinstall{}, fmt.Errorf("library %q is described in two different ways", l.ID)
		}
		libraries[l.ID] = l
		out.Addons = append(out.Addons, e)
	}
	return out, nil
}

func parseAddonPreinstallEntry(data []byte) (AddonPreinstallEntry, error) {
	var out AddonPreinstallEntry
	o, err := strictjson.Object(data, "id", "bundle", "required", "credentialHosts", "library", "librarySourcesDigest")
	if err != nil {
		return out, err
	}
	var hosts []string
	for name, into := range map[string]any{"id": &out.ID, "bundle": &out.Bundle, "required": &out.Required, "credentialHosts": &hosts, "librarySourcesDigest": &out.LibrarySourcesDigest} {
		if err := preinstallField(o, name, into); err != nil {
			return out, err
		}
	}
	if out.LibrarySourcesDigest != "" && !preinstallDigest.MatchString(out.LibrarySourcesDigest) {
		return out, fmt.Errorf("librarySourcesDigest requires a sha256 package digest")
	}
	if !contract.ValidAddonID(out.ID) {
		return out, fmt.Errorf("invalid add-on id")
	}
	if !filepath.IsAbs(out.Bundle) {
		return out, fmt.Errorf("bundle must be an absolute path")
	}
	if len(hosts) > 32 {
		return out, fmt.Errorf("more than 32 credentialHosts")
	}
	for _, h := range hosts {
		host, ok := contract.NormalizeCredentialHost(h)
		if !ok {
			// The value is not echoed: a pasted URL may hold a password.
			return out, fmt.Errorf("credentialHosts takes a host or host:port, without scheme, path, wildcard or user")
		}
		if !slices.Contains(out.CredentialHosts, host) {
			out.CredentialHosts = append(out.CredentialHosts, host)
		}
	}
	l, err := strictjson.Object(o["library"], "id", "url", "channel", "issuer", "identity", "identityRegex", "sourceRepository")
	if err != nil {
		return out, fmt.Errorf("library: %w", err)
	}
	lib := &out.Library
	for name, into := range map[string]any{"id": &lib.ID, "url": &lib.URL, "channel": &lib.Channel, "issuer": &lib.Issuer, "identity": &lib.Identity, "identityRegex": &lib.IdentityRegex, "sourceRepository": &lib.SourceRepository} {
		if err := preinstallField(l, name, into); err != nil {
			return out, fmt.Errorf("library: %w", err)
		}
	}
	// "local-file" is the identity of an unsigned upload.
	if !preinstallSourceID.MatchString(lib.ID) || lib.ID == "local-file" {
		return out, fmt.Errorf("library: invalid id")
	}
	u, err := url.Parse(lib.URL)
	if err != nil || (u.Scheme != "oci" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return out, fmt.Errorf("library: url must be an oci:// or https:// address without a user")
	}
	policy := lib.SignerPolicy()
	if err := policy.Check(); err != nil {
		return out, fmt.Errorf("library: %w", err)
	}
	if !policy.ValidForAddon() {
		return out, fmt.Errorf("library: an identityRegex requires a sourceRepository")
	}
	return out, nil
}
