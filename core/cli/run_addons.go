// SPDX-License-Identifier: MIT
package cli

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
)

// containerPermissionsDocs is the docs section on the user a container runs
// as and the folders it must be able to write.
const containerPermissionsDocs = "https://localai.io/docs/start/install/containers/#container-user-and-permissions"

// localAddonOwnerID names the one instance of a single-node run. It is also the
// owner, so the node supervises the add-ons itself.
const localAddonOwnerID = "local"

// The roles of --addons-role.
const (
	addonRoleCombined = "combined"
	addonRoleOwner    = "owner"
	addonRoleFrontend = "frontend"
)

// addonRoleFlags holds the flags that choose how this process takes part in the
// add-on owner. The zero value is the combined role of a single node.
type addonRoleFlags struct {
	Role         string
	OwnerAddress string
	OwnerListen  string
	CarrierDir   string
}

// addonConfigFor derives the add-on owner configuration from the run flags. In
// the combined role (the default) the node is its own owner and only the
// on/off switch and the ownership mode matter. In the owner and frontend roles
// the owner is its own workload: the carrier keys come from a key directory
// and the frontend never touches the owner's files.
//
// An empty mode takes the documented default: local-owner when authentication
// is off, named-user when it is on. An explicit mode always wins. Named-user
// needs the account database, so an explicit named-user without
// authentication leaves the owner off with a warning instead of stopping the
// server.
func addonConfigFor(enabled bool, mode, dataPath string, authEnabled bool, roleFlags addonRoleFlags) (config.AddonConfig, error) {
	if !enabled {
		// Add-ons off means no carrier, no keys and no owner address, so a role
		// flag cannot matter. A frontend with add-ons off starts without them.
		if roleFlags.Role != "" || roleFlags.OwnerAddress != "" || roleFlags.OwnerListen != "" || roleFlags.CarrierDir != "" {
			xlog.Info("Add-ons are off: the --addons-role, --addons-owner-address, --addons-owner-listen and --addons-carrier-dir flags are ignored")
		}
		return config.AddonConfig{}, nil
	}
	if mode == "" {
		// The documented default for an install that did not choose a mode.
		// With authentication off there are no accounts, so the one shared
		// local owner is what makes add-ons usable; with authentication on,
		// every account keeps its own access. This is the one place that
		// resolves the default. It is an explicit, documented default for
		// auth-off installs, not an inference from the request or the network,
		// and a flag or environment value always wins over it.
		mode = auth.AddonModeNamedUser
		if !authEnabled {
			mode = auth.AddonModeLocalOwner
		}
	}
	switch mode {
	case auth.AddonModeNamedUser, auth.AddonModeLocalOwner:
	default:
		return config.AddonConfig{}, fmt.Errorf("--addons-ownership-mode: %q is not valid; use %q or %q", mode, auth.AddonModeNamedUser, auth.AddonModeLocalOwner)
	}
	if mode == auth.AddonModeNamedUser && !authEnabled {
		xlog.Warn("Add-ons are off: named-user ownership needs authentication. Enable authentication, or set --addons-ownership-mode=local-owner to let every caller share the owner's authority")
		return config.AddonConfig{}, nil
	}
	role := roleFlags.Role
	if role == "" {
		role = addonRoleCombined
	}
	switch role {
	case addonRoleCombined:
		if roleFlags.OwnerAddress != "" {
			return config.AddonConfig{}, fmt.Errorf("--addons-owner-address: only for --addons-role=%s or --addons-role=%s, not %s", addonRoleOwner, addonRoleFrontend, addonRoleCombined)
		}
		if roleFlags.CarrierDir != "" {
			return config.AddonConfig{}, fmt.Errorf("--addons-carrier-dir: only for --addons-role=%s or --addons-role=%s, not %s", addonRoleOwner, addonRoleFrontend, addonRoleCombined)
		}
	case addonRoleOwner, addonRoleFrontend:
		return splitAddonConfig(role, mode, dataPath, roleFlags)
	default:
		return config.AddonConfig{}, fmt.Errorf("--addons-role: %q is not valid; use %q, %q or %q", role, addonRoleCombined, addonRoleOwner, addonRoleFrontend)
	}
	// The owner refuses a link anywhere in its root, so the root is the path
	// with its links resolved: /home is a link on Fedora Atomic desktops, and
	// a home folder must not keep the owner from starting.
	root, err := system.ResolveLinks(filepath.Join(dataPath, "addons"))
	if err != nil {
		return config.AddonConfig{}, err
	}
	// A container started as a user that does not own the data folder
	// (docker --user, Kubernetes runAsUser) cannot create the add-on folder.
	// The rest of LocalAI can still serve the models it has, so start without
	// add-ons and say why, as the startup check of the other folders does,
	// instead of stopping the server.
	if bad := system.CheckWritable([]system.Folder{{Name: "addons", Path: root}}); len(bad) > 0 {
		xlog.Error("Add-ons are off: LocalAI cannot write the add-on folder. Give the data folder to the user LocalAI runs as, or run it as its owner, and restart. See "+containerPermissionsDocs,
			"folder", system.FormatUnwritable(bad), "uid", os.Getuid(), "gid", os.Getgid())
		return config.AddonConfig{Unwritable: true}, nil
	}
	transport, address, err := gateway.NewLoopbackCarrierConfig(localAddonOwnerID, root)
	if err != nil {
		return config.AddonConfig{}, fmt.Errorf("add-on owner transport: %w", err)
	}
	return config.AddonConfig{
		Enabled:    true,
		InstanceID: localAddonOwnerID, OwnerID: localAddonOwnerID, OwnerAddress: transport.OwnerAddress,
		StorageID: "local", Root: root, ListenAddress: address, Transport: transport,
		OwnershipMode: mode,
	}, nil
}

// splitAddonConfig builds the configuration of the owner role or the frontend
// role. Both use the fixed carrier identities, so a root made by a single node
// keeps passing the owner identity check. The frontend never
// creates or opens the owner's files.
func splitAddonConfig(role, mode, dataPath string, f addonRoleFlags) (config.AddonConfig, error) {
	if f.OwnerAddress == "" {
		return config.AddonConfig{}, fmt.Errorf("--addons-owner-address is required with --addons-role=%s", role)
	}
	if f.CarrierDir == "" {
		return config.AddonConfig{}, fmt.Errorf("--addons-carrier-dir is required with --addons-role=%s", role)
	}
	port, err := ownerAddressPort(f.OwnerAddress)
	if err != nil {
		return config.AddonConfig{}, err
	}
	transport, err := gateway.LoadCarrierConfig(f.CarrierDir, role, f.OwnerAddress)
	if err != nil {
		return config.AddonConfig{}, fmt.Errorf("--addons-carrier-dir: %w", err)
	}
	c := config.AddonConfig{
		Enabled:    true,
		InstanceID: transport.InstanceID, OwnerID: gateway.OwnerIdentity, OwnerAddress: f.OwnerAddress,
		StorageID: "local", Transport: transport, OwnershipMode: mode,
	}
	// A frontend keeps no add-on state, so it has no root: Root stays empty.
	if role == addonRoleFrontend {
		return c, nil
	}
	c.DedicatedOwner = true
	c.Root, err = system.ResolveLinks(filepath.Join(dataPath, "addons"))
	if err != nil {
		return config.AddonConfig{}, err
	}
	c.ListenAddress = f.OwnerListen
	if c.ListenAddress == "" {
		c.ListenAddress = ":" + port
	}
	return c, nil
}

// ownerAddressPort checks that the owner address is https://host:port with no
// path, and returns the port.
func ownerAddressPort(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("--addons-owner-address: %q must look like https://host:port, with no path", address)
	}
	_, port, err := net.SplitHostPort(u.Host)
	if err != nil || port == "" {
		return "", fmt.Errorf("--addons-owner-address: %q must name a port, like https://host:port", address)
	}
	return port, nil
}

// libraryOptionFor returns the startup option that joins the galleries the
// flags named with the library sources. The sources live in the owner's root,
// and the option writes to them, so the frontend role must not apply it: it
// reads only the galleries the flags named. Library sources are managed on the
// owner.
func libraryOptionFor(r *RunCMD) config.AppOption {
	if r.AddonsRole == addonRoleFrontend {
		xlog.Info("Add-on frontend: library sources are managed on the add-on owner; reading only --galleries and --backend-galleries")
		return func(*config.ApplicationConfig) {}
	}
	apply := library.Option(r.DataPath, r.AddonsOfficialLibrary, r.AddonsBackendLibrary, r.OfficialLibraries)
	return func(o *config.ApplicationConfig) {
		apply(o)
		warnOCISourcesWithoutCredentials(r.DataPath, r.AddonsOfficialLibrary, r.AddonsBackendLibrary)
	}
}

// warnOCISourcesWithoutCredentials logs one warning when an enabled oci://
// add-on library is configured and this process loaded no credentials file.
// Such a library is read from a registry, and a private one answers 401
// without a rule. Saying so at start is cheaper than a refresh error the
// admin finds later. Only the add-on owner process reads sources, so the
// frontend role never calls this.
func warnOCISourcesWithoutCredentials(dataPath string, official, backendLibrary bool) {
	if credentials.Default() != nil {
		return
	}
	store, err := library.Open(dataPath, official, backendLibrary)
	if err != nil {
		return
	}
	for _, e := range store.Entries() {
		if e.Kind == catalog.KindAddon && e.Format != catalog.FormatGallery && e.Enabled && !e.Removed && !e.Suspended &&
			catalog.IsOCIAddress(e.URL) {
			xlog.Warn("An add-on library is read from an oci:// address and no credentials file is loaded: a private registry needs a credentials file rule (in <data-path>/credentials.yaml or the file LOCALAI_CREDENTIALS_FILE names) or a docker login", "source", e.ID)
			return
		}
	}
}
