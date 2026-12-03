// SPDX-License-Identifier: MIT
package server

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/addons/tables"
	"github.com/mudler/LocalAI/addons/tables/internal/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
	"github.com/mudler/LocalAI/pkg/addons/sdk/hostclient"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Hooks let a test-only executable change what the one product executable
// does. The product's main passes the zero value, which changes nothing.
type Hooks struct {
	// Store receives the open store and the add-on's data directory before the
	// protocol is served.
	Store func(st *store.Store, dataDir string)
	// Runtime wraps the runtime the protocol serves.
	Runtime func(rt contract.Runtime, dataDir string) contract.Runtime
}

// Run is the whole behaviour of the Tables executable: the owner starts it
// with "--localai-addon-v1" and hands it a loopback listener and the startup
// channel (see protocol.Listener and protocol.StartupChannel). It returns the
// process exit code.
func Run(args []string, hooks Hooks) int {
	if len(args) != 2 || args[1] != "--localai-addon-v1" {
		return 2
	}
	channel, err := protocol.StartupChannel()
	if err != nil {
		return 3
	}
	startup, rest, err := protocol.ReadStartup(channel)
	if err != nil || !filepath.IsAbs(startup.DataDir) {
		return 3
	}
	// The owner closing the startup channel, or a signal, ends the serve below
	// and Run returns, so the store is closed by its defer.
	ctx, stop := protocol.StopWithParent(context.Background(), rest)
	defer stop()
	listener, err := protocol.Listener()
	if err != nil {
		return 6
	}
	// A staged export of an earlier process has no handle any more.
	exports := filepath.Join(startup.DataDir, "exports")
	if err := ClearExports(exports); err != nil {
		return 7
	}
	// An export never exceeds the host's bound for one file.
	st, err := store.Open(filepath.Join(startup.DataDir, "tables"), store.Options{ExportMaxBytes: min(store.DefaultExportBytes, startup.Limits.ArtifactBytes)})
	if err != nil {
		return 7
	}
	defer func() { _ = st.Close() }()
	// The owner stopped every other process on this data before it started
	// this one, so the migration runs with exclusive ownership. Its progress is
	// in migration.json for the host; data in a format this build cannot read
	// stops the start and is left as it is.
	if err := st.Upgrade(context.Background(), filepath.Join(startup.DataDir, "migration.json")); err != nil {
		return 9
	}
	if hooks.Store != nil {
		hooks.Store(st, startup.DataDir)
	}
	m, err := contract.ParseManifest(tables.Manifest)
	if err != nil {
		return 7
	}
	// The changes of rows are reported with events.emit, under the live call
	// that made them.
	var rt contract.Runtime = &Tables{Store: st, ExportDir: exports, Emitter: events.NewEmitter(m.Capabilities.Events, hostclient.New(startup))}
	if hooks.Runtime != nil {
		rt = hooks.Runtime(rt, startup.DataDir)
	}
	if err := protocol.Serve(ctx, listener, startup, rt); err != nil {
		return 8
	}
	return 0
}
