// SPDX-License-Identifier: MIT
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"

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
	// CredentialHosts are normalised host or host:port names.
	CredentialHosts []string
	Library         AddonPreinstallLibrary
}

// AddonPreinstallLibrary is the library an entry belongs to. Its signer is the
// one the bundle must satisfy.
type AddonPreinstallLibrary struct {
	ID, URL, Channel, Issuer, Identity string
}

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

// strictObject decodes one JSON object whose keys are exactly of the allowed
// set, each at most once and never null. encoding/json matches struct fields
// without case and lets a later duplicate win, which a deployment file must not.
func strictObject(data []byte, allowed ...string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("expected an object")
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		key, ok := t.(string)
		if !ok || !slices.Contains(allowed, key) {
			return nil, fmt.Errorf("unknown field %q", key)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("field %q appears twice", key)
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		if string(value) == "null" {
			return nil, fmt.Errorf("field %q is null", key)
		}
		out[key] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing data")
	}
	return out, nil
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
	o, err := strictObject(data, "schemaVersion", "trustedRoot", "addons")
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
	o, err := strictObject(data, "id", "bundle", "required", "credentialHosts", "library")
	if err != nil {
		return out, err
	}
	var hosts []string
	for name, into := range map[string]any{"id": &out.ID, "bundle": &out.Bundle, "required": &out.Required, "credentialHosts": &hosts} {
		if err := preinstallField(o, name, into); err != nil {
			return out, err
		}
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
	l, err := strictObject(o["library"], "id", "url", "channel", "issuer", "identity")
	if err != nil {
		return out, fmt.Errorf("library: %w", err)
	}
	lib := &out.Library
	for name, into := range map[string]any{"id": &lib.ID, "url": &lib.URL, "channel": &lib.Channel, "issuer": &lib.Issuer, "identity": &lib.Identity} {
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
	if lib.Issuer == "" || lib.Identity == "" {
		return out, fmt.Errorf("library: issuer and identity are required")
	}
	return out, nil
}
