package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// StudioProvider returns the studio loop's model provider. Its transport gets
// the HTTP router once the server has built it, so the loop reaches the model
// through the same chat route as any client, in memory.
func (a *Application) StudioProvider() *provider.Provider {
	return a.studioProvider
}

// StudioStore returns the store of the studio loop. It is never nil after New
// succeeds: it is GORM on the auth database when there is one, JSON files under
// the data path when there is not, and memory only when there is no data path.
// A cluster has PostgreSQL, so it always gets the GORM store; the JSON store is
// for one process.
func (a *Application) StudioStore() store.Store {
	return a.studioStore
}

// initStudioStore picks the store. It must run after the auth database is
// opened. With the chats switched off it builds nothing, and every later step
// that needs the store (the service, the reaper, the triggers, the connectors)
// finds it nil and does not start.
func (a *Application) initStudioStore() {
	if a.applicationConfig.DisableChats {
		xlog.Info("Chats are turned off (LOCALAI_DISABLE_CHATS): no chats, agents, triggers, connectors or jobs will start")
		return
	}
	var (
		s    store.Store
		ag   agents.Store
		cs   connectors.Store
		ms   mcpconns.Store
		pj   projects.Store
		kind string
		err  error
	)
	switch {
	case a.authDB != nil:
		if s, err = store.NewGORM(a.authDB); err == nil {
			if ag, err = agents.NewGORM(a.authDB); err == nil {
				if cs, err = connectors.NewGORM(a.authDB); err == nil {
					if ms, err = mcpconns.NewGORM(a.authDB); err == nil {
						pj, err = projects.NewGORM(a.authDB)
					}
				}
			}
		}
		kind = "gorm"
	case a.applicationConfig.DataPath != "":
		dir := filepath.Join(a.applicationConfig.DataPath, "chats")
		if s, err = store.NewJSON(dir); err == nil {
			if ag, err = agents.NewJSON(filepath.Join(dir, "agents")); err == nil {
				if cs, err = connectors.NewJSON(filepath.Join(dir, "connectors")); err == nil {
					if ms, err = mcpconns.NewJSON(filepath.Join(dir, "mcp-connectors")); err == nil {
						pj, err = projects.NewJSON(filepath.Join(dir, "projects"))
					}
				}
			}
		}
		kind = "json"
	default:
		if s, err = store.NewJSON(""); err == nil {
			if ag, err = agents.NewJSON(""); err == nil {
				if cs, err = connectors.NewJSON(""); err == nil {
					if ms, err = mcpconns.NewJSON(""); err == nil {
						pj, err = projects.NewJSON("")
					}
				}
			}
		}
		kind = "memory"
	}
	if err != nil {
		xlog.Warn("Chats disabled: failed to initialise its store", "kind", kind, "error", err)
		return
	}
	a.studioStore, a.studioAgents, a.studioConnStore, a.studioStoreKind = s, ag, cs, kind
	a.studioMCPStore = ms
	// Keep the same key management as MCP. The model grant has its own
	// storage and is never included in a user's connector list.
	a.cloudAuth, err = modelauth.New(a.authDB, a.applicationConfig.DataPath, func(ctx context.Context) ([]byte, error) {
		return cs.EnsureKey(ctx, connectors.NewKey)
	})
	if err != nil {
		xlog.Warn("Cloud proxy OAuth unavailable", "error", err)
	}
	a.studioProjectStore = pj
	if err := a.initStudioTriggerStore(); err != nil {
		xlog.Warn("Triggers disabled: failed to initialise their store", "error", err)
	}
	if err := a.initStudioWorkflowStore(); err != nil {
		xlog.Warn("Workflows disabled: failed to initialise their store", "error", err)
	}
	if err := a.initStudioLoopStore(); err != nil {
		xlog.Warn("Loops disabled: failed to initialise their store", "error", err)
	}
	if err := a.initStudioHandoverStore(); err != nil {
		xlog.Warn("Handovers disabled: failed to initialise their store", "error", err)
	}
	a.initStudioJobStore()
	a.migrateStudioPermissions()
}
