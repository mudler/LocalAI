// SPDX-License-Identifier: MIT

package carriertest

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// FollowingAddon is the manifest of an add-on "runner" whose delegated agent
// runs follow the agent's tools.
const FollowingAddon = `{"schemaVersion":1,"id":"runner","version":"1.0.0","executable":"bin/sample","os":"linux","arch":"amd64","host":{"min":1,"max":2},"api":{"min":2,"max":2},"protocol":{"min":1,"max":1},"dataFormat":{"min":1,"max":2},"featureLevel":40,"capabilities":{"service":true,"tools":["lookup"],"hostOperations":{"optional":["agent.run"]},"delegation":{"runTools":"agent"}}}`

// OwnerManager is the manager of an add-on owner under dir, with the add-on of
// manifest installed by admin and enabled. admin is the only administrator.
// Close the manager when done.
func OwnerManager(ctx context.Context, dir string, admin contract.Actor, addonID, manifest string) (*addons.Manager, error) {
	check := func(_ context.Context, a contract.Actor) error {
		if a != admin {
			return errors.New("denied")
		}
		return nil
	}
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	for _, f := range [][2]string{{"manifest.json", manifest}, {"bin/sample", "binary"}} {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0755, Size: int64(len(f[1]))}); err != nil {
			return nil, err
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	// The package and the library are read only while it installs.
	artifact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive.Bytes()) }))
	defer artifact.Close()
	release := catalog.Release{ID: addonID, Name: addonID, Version: "1.0.0", Artifact: artifact.URL + "/package.tar", Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(archive.Bytes())), OS: "linux", Arch: "amd64"}
	library := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = catalog.WriteIndex(w, []catalog.Release{release}) }))
	defer library.Close()
	sources, err := catalog.NewSources(filepath.Join(dir, "sources.json"), check, catalog.CredentialResolver{})
	if err != nil {
		return nil, err
	}
	if err = sources.Save(ctx, admin, catalog.Source{ID: "test", Name: "Test", URL: library.URL, Enabled: true, AllowLoopbackHTTP: true}); err != nil {
		return nil, err
	}
	if _, err = sources.Refresh(ctx, "test"); err != nil {
		return nil, err
	}
	c := catalog.Catalog{Sources: sources, TargetOS: "linux", TargetArch: "amd64"}
	cfg := addons.OwnerConfig{InstanceID: Owner, OwnerID: Owner, OwnerAddress: "https://owner.example", StorageID: "disk", Root: filepath.Join(dir, "owner")}
	installer := &packages.Installer{Root: filepath.Join(cfg.Root, "packages"), Catalog: c, Host: contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"}}
	m, err := addons.NewManager(ctx, cfg, c, installer, check)
	if err != nil {
		return nil, err
	}
	for _, cmd := range []addons.LifecycleCommand{
		{OperationID: "install-" + addonID, AddonID: addonID, Action: "install", SourceID: "test", Version: "1.0.0"},
		{OperationID: "enable-" + addonID, AddonID: addonID, Action: "enable", Generation: 1},
	} {
		if _, err = m.Submit(ctx, admin, cmd); err != nil {
			return nil, errors.Join(err, m.Close())
		}
	}
	return m, nil
}
