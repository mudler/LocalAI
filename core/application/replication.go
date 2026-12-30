// SPDX-License-Identifier: MIT

package application

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/replication"
	"github.com/mudler/LocalAI/core/services/storage"
)

func (a *Application) Replication() *replication.Coordinator { return a.replica.Load() }

// AdmitMutation is shared by HTTP and background work. Once admitted, an
// operation may finish. Recovery, authentication and reads remain available.
func (a *Application) AdmitMutation() error {
	service := a.Replication()
	if service == nil && a.applicationConfig != nil && a.applicationConfig.WaitForReplication {
		return replication.ErrBlocked
	}
	if service.Blocked() {
		return replication.ErrBlocked
	}
	return nil
}

// StartReplication runs on a standalone data owner. A distributed frontend
// cannot see the add-on owner's volume or all node-local data.
func (a *Application) StartReplication(ctx context.Context, address, tokenFile, standby, collectionStandby string, enable bool, extra ...replication.Provider) (func(), error) {
	if address == "" && tokenFile == "" && standby == "" && collectionStandby == "" && !enable {
		return func() {}, nil
	}
	cfg := a.ApplicationConfig()
	if cfg.Distributed.Enabled || cfg.Addons.Frontend || cfg.Addons.DedicatedOwner {
		return nil, errors.New("replication requires a standalone application owner")
	}
	if cfg.DataPath == "" || cfg.DataPath == "-" {
		return nil, errors.New("replication requires a persistent data path")
	}
	peer, err := replication.NewPeer(address, tokenFile)
	if err != nil {
		return nil, err
	}
	local := replication.Local{
		Data:            cfg.DataPath,
		Models:          cfg.SystemState.Model.ModelsPath,
		Backends:        cfg.SystemState.Backend.BackendsPath,
		Configuration:   cfg.DynamicConfigsDir,
		Content:         cfg.GeneratedContentDir,
		Uploads:         cfg.UploadDir,
		Collections:     cfg.Collections.StateDir,
		CollectionDB:    cfg.Collections.CollectionDBPath,
		Database:        cfg.Auth.DatabaseURL,
		Addons:          cfg.Addons.Root,
		PostgresStandby: standby,
		TokenFile:       tokenFile,
		Extra:           extra,
	}
	if cfg.Collections.VectorEngine == "postgres" {
		local.CollectionPostgres = cfg.Collections.DatabaseURL
		local.CollectionStandby = collectionStandby
	}
	if a.addonManager != nil && a.addonManager.PublisherStore() != nil {
		local.BackupPublishers = a.addonManager.PublisherStore().BackupFile
	}
	local.Objects, err = a.workspaceObjects(func(ctx context.Context, conf storage.S3Config) (storage.ObjectStore, error) {
		return storage.NewS3Store(ctx, conf)
	})
	if err != nil {
		return nil, err
	}
	c, err := replication.New(filepath.Join(cfg.DataPath, "replication"), peer, local.Providers)
	if err != nil {
		return nil, err
	}
	if settings := c.Status(); enable && !settings.Settings.Enabled {
		settings.Settings.Enabled = true
		if err = c.Configure(settings.Settings, settings.Revision); err != nil {
			return nil, err
		}
	}
	if !a.replica.CompareAndSwap(nil, c) {
		return nil, errors.New("replication already started")
	}
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); c.Run(run) }()
	return func() { cancel(); <-done; a.replica.CompareAndSwap(c, nil) }, nil
}
