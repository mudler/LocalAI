package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/xlog"
)

// StudioMCPConnectors returns the service that keeps the MCP connectors users
// defined, or nil when the chats have no store.
func (a *Application) StudioMCPConnectors() *mcpconns.Service { return a.studioMCPConns }

// initStudioMCPConnectors builds the connectors service. It shares the sealing
// key of the Telegram connectors: one key per instance, a sealed value tied to
// its record and owner.
func (a *Application) initStudioMCPConnectors() {
	if a.studioMCPStore == nil || a.studioConnStore == nil {
		return
	}
	svc, err := mcpconns.New(mcpconns.Options{
		Store:        a.studioMCPStore,
		Key:          func(ctx context.Context) ([]byte, error) { return a.studioConnStore.EnsureKey(ctx, connectors.NewKey) },
		Permitted:    a.studioMCPPermitted,
		IsAdmin:      a.studioIsAdmin,
		AllowPrivate: func() bool { return a.applicationConfig.MCPConnectorsAllowPrivate },
		// A local command would run on whichever frontend serves the request.
		Distributed:  a.Distributed() != nil,
		StdioRefused: a.applicationConfig.MCPStdioError,
		CallTimeout:  a.studioMCPCallTimeout(),
		FileLimits:   a.studioMCPFileLimits,
	})
	if err != nil {
		return
	}
	a.studioMCPConns = svc
}

// studioMCPFileLimits are the limits of the files kept from one tool result,
// as the settings say now.
func (a *Application) studioMCPFileLimits() mcpconns.FileLimits {
	return mcpconns.FileLimits{
		Files: a.applicationConfig.EffectiveChatsMCPResultMaxFiles(),
		Bytes: a.applicationConfig.EffectiveChatsMCPResultMaxMB() << 20,
	}
}

// studioMCPCallTimeout is how long a connector tool call may run: the MCP tool
// timeout the model's MCP servers have (360 s unless the distributed config
// sets another), not the connector package default of 60 s. A research or
// document tool behind a connector takes minutes; at 60 s the chat dropped it
// ("client is closing").
func (a *Application) studioMCPCallTimeout() time.Duration {
	return a.applicationConfig.Distributed.MCPToolTimeoutOrDefault()
}

// studioMCPPermitted says whether a user may use MCP now: the server has not
// turned it off and the user has the MCP feature. It is asked on every use.
func (a *Application) studioMCPPermitted(ctx context.Context, user string) bool {
	if a.applicationConfig.DisableMCP {
		return false
	}
	if a.authDB == nil {
		return true
	}
	u, err := a.loadStudioUser(ctx, user)
	return err == nil && auth.HasFeatureAccess(a.authDB, u, auth.FeatureMCP)
}

// studioIsAdmin says whether a user is an administrator. With auth off the
// local owner counts as one.
func (a *Application) studioIsAdmin(ctx context.Context, user string) bool {
	if a.studioUsers() == nil {
		return true
	}
	u, err := a.loadStudioUser(ctx, user)
	return err == nil && u.Role == auth.RoleAdmin
}

// studioMCPModelConfig is the config whose MCP servers a chat with model uses:
// for an alias, the target with the alias's profile, as the chat route resolves
// it. The route runs no server tool for a chat, so this is the only way an
// alias gives a chat its tools.
func (a *Application) studioMCPModelConfig(model string) (config.ModelConfig, bool) {
	bcl := a.ModelConfigLoader()
	cfg, ok := bcl.GetModelConfig(model)
	if !ok {
		cfg, ok = bcl.GetModelConfig(config.TrimLatestTag(model))
	}
	if !ok {
		return config.ModelConfig{}, false
	}
	resolved, _, err := bcl.ResolveAlias(&cfg)
	if err != nil {
		xlog.Warn("Chats: cannot resolve the model alias for MCP", "model", model, "error", err)
		return config.ModelConfig{}, false
	}
	out := *resolved
	out.MCP = out.EffectiveMCP()
	return out, true
}

// studioModelMCPServers lists the servers of the model's own MCP configuration
// for the per-chat switches. It is empty when the user may not use MCP.
func (a *Application) studioModelMCPServers(ctx context.Context, user, model string) []studio.ModelMCPServer {
	cfg, ok := a.studioMCPModelConfig(model)
	if !ok || !cfg.MCP.HasMCPServers() || !a.studioMCPPermitted(ctx, user) {
		return nil
	}
	names, err := cfg.MCP.ServerNames()
	if err != nil {
		return nil
	}
	// The digest changes with any change of the model's MCP configuration:
	// an add-on run keeps the tools of these servers only while it is the
	// one the person allowed.
	sum := sha256.Sum256([]byte(cfg.MCP.Servers + "\x00" + cfg.MCP.Stdio))
	digest := hex.EncodeToString(sum[:8])
	out := make([]studio.ModelMCPServer, len(names))
	for i, n := range names {
		out[i] = studio.ModelMCPServer{Name: n, Auto: cfg.MCP.Auto, Digest: digest}
	}
	return out
}
