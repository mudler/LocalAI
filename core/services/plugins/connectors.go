package plugins

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/plugins/content"
	"github.com/mudler/LocalAI/core/services/plugins/store"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
)

// GuestRoot is where a chat sees the packages: CLAUDE_PLUGIN_ROOT of a
// plugin is GuestRoot/<digest-hex>.
const GuestRoot = "/workspace/shared-plugins"

// Reasons a remote MCP server of a plugin gets no connector.
const (
	// ServerNeedsSettings: the server uses a setting the person has not
	// given.
	ServerNeedsSettings = "needs setup"
	// ServerConfirmAddress: the person has not confirmed the address the
	// server connects to, for example after an update moved it.
	ServerConfirmAddress = "the address needs your confirmation"
	// ServerNeedsEnv: the address or the headers use a variable the plugin
	// does not define. LocalAI never gives the server's environment.
	ServerNeedsEnv = "needs a variable that LocalAI does not give"
	// ServerUnknownSetting: it uses a setting the plugin does not declare.
	ServerUnknownSetting = "uses a setting the plugin does not declare"
	// ServerSecretInURL: it puts a secret setting in the address, which is
	// stored and shown as it is.
	ServerSecretInURL = "puts a secret setting in its address; LocalAI sends secrets only in headers"
	// ServerNotSupported: a WebSocket server; connectors have no WebSocket
	// transport.
	ServerNotSupported = "WebSocket servers are not supported"
	// ServerLocal: a stdio server, which runs in the Sandbox in a later
	// version.
	ServerLocal = "runs a local command (later version)"
	// ServerOverLimit: the plugin has more remote servers than one plugin
	// may turn into connectors.
	ServerOverLimit = "over the limit of connectors of one plugin"
)

// MaxPluginConnectors is the most connectors one plugin makes for a user.
// The connectors of plugins do not count against the limit of a user's own
// connectors, so without a cap of their own 50 installs could make hundreds.
const MaxPluginConnectors = 5

// RemoteServer is an http or sse MCP server of a plugin with its templates
// expanded: what its connector uses.
type RemoteServer struct {
	Name    string
	URL     string
	Headers map[string]string
	// Revision changes when the person saves settings the server uses, so
	// that the connector is made again.
	Revision string
	// Redact are the secret values the server receives. The connector keeps
	// them out of errors, logs and tool results.
	Redact []string
}

// ConnectorServers returns servers in the form the MCP connectors service
// takes.
func ConnectorServers(servers []RemoteServer) []mcpconns.PluginServer {
	out := make([]mcpconns.PluginServer, len(servers))
	for i, r := range servers {
		out[i] = mcpconns.PluginServer(r)
	}
	return out
}

// SkippedServer is an MCP server of a plugin that gets no connector, with
// the reason.
type SkippedServer struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// PluginRoot returns CLAUDE_PLUGIN_ROOT of the package digest in a chat.
func PluginRoot(digest string) string { return GuestRoot + "/" + content.DigestHex(digest) }

// RemoteServers returns the MCP servers of a plugin that connectors serve for
// a person with the settings set, and the others with the reason they are
// skipped. See planServer for what expands. A server that uses a setting is
// served only at the origin, and with the secrets, the person confirmed.
func RemoteServers(m Model, digest string, set Settings) (servers []RemoteServer, skipped []SkippedServer) {
	opts := options(m)
	for _, ref := range m.MCPServers {
		switch ref.Type {
		case "http", "sse":
		case "ws":
			skipped = append(skipped, SkippedServer{ref.Name, ServerNotSupported})
			continue
		default:
			skipped = append(skipped, SkippedServer{ref.Name, ServerLocal})
			continue
		}
		p := planServer(ref, digest, opts, set)
		if p.reason == "" && p.uses {
			if covered, _ := unconfirmed(set.confirmed[ref.Name], p.server.URL, p.secrets); !covered {
				p.reason = ServerConfirmAddress
			}
		}
		if p.reason != "" {
			skipped = append(skipped, SkippedServer{ref.Name, p.reason})
			continue
		}
		if len(servers) >= MaxPluginConnectors {
			skipped = append(skipped, SkippedServer{ref.Name, ServerOverLimit})
			continue
		}
		servers = append(servers, p.server)
	}
	return servers, skipped
}

// HasRemoteServers reports whether the plugin declares an http or sse server,
// whatever the settings of a person.
func (m Model) HasRemoteServers() bool {
	return slices.ContainsFunc(m.MCPServers, func(r MCPRef) bool { return r.Type == "http" || r.Type == "sse" })
}

// ConnectorSync keeps the connectors that plugins own. The chats' MCP
// connectors service implements it.
type ConnectorSync interface {
	// SyncPluginConnectors makes the connectors of an install for one user
	// match servers. It is idempotent.
	SyncPluginConnectors(ctx context.Context, principal, installID, plugin, digest string, servers []RemoteServer) error
	// DropPluginConnectors deletes the connectors of an install: those of
	// principal, or of every user when all is set.
	DropPluginConnectors(ctx context.Context, principal, installID string, all bool) error
	// ResyncPluginConnectors makes the connectors of an install match what
	// serversFor gives each user who has them, after the install changed
	// package.
	ResyncPluginConnectors(ctx context.Context, installID, plugin, digest string, serversFor func(ctx context.Context, principal string) ([]RemoteServer, error)) error
}

// syncConnectors makes the connectors of an install for one user follow the
// user's choice. A failure is logged: the next turn of the user's chats
// tries again.
func (s *Service) syncConnectors(ctx context.Context, principal, installID string, on bool) {
	if s.conns == nil {
		return
	}
	if !on {
		if err := s.conns.DropPluginConnectors(ctx, principal, installID, false); err != nil {
			xlog.Warn("plugins: remove the connectors of a plugin", "install", installID, "error", err)
		}
		return
	}
	in, err := s.getInstall(ctx, installID)
	if err != nil {
		xlog.Warn("plugins: read an install for its connectors", "install", installID, "error", err)
		return
	}
	pkg, err := s.st.Package(ctx, in.Digest)
	if err != nil {
		xlog.Warn("plugins: read a package for its connectors", "install", installID, "error", err)
		return
	}
	var m Model
	if err := json.Unmarshal(pkg.Model, &m); err != nil {
		xlog.Warn("plugins: read the model of a package", "digest", in.Digest, "error", err)
		return
	}
	servers, err := s.serversFor(ctx, principal, installID, in.Digest, m)
	if err != nil {
		xlog.Warn("plugins: read the settings of a plugin", "install", installID, "error", err)
		return
	}
	if err := s.conns.SyncPluginConnectors(ctx, principal, installID, m.Name, in.Digest, servers); err != nil {
		xlog.Warn("plugins: make the connectors of a plugin", "install", installID, "error", err)
	}
}

// dropConnectors deletes the connectors of an install for every user, for an
// install that goes.
func (s *Service) dropConnectors(ctx context.Context, installID string) {
	if s.conns == nil {
		return
	}
	if err := s.conns.DropPluginConnectors(ctx, "", installID, true); err != nil {
		xlog.Warn("plugins: remove the connectors of an install", "install", installID, "error", err)
	}
}

// followConnectors makes the connectors of an install follow its new
// package pkg, after an update or a rollback. When the change added code,
// the install is off for every user until they turn it on again, so its
// connectors go; the re-enable makes them again.
func (s *Service) followConnectors(ctx context.Context, installID string, pkg store.Package, reenable bool) {
	if s.conns == nil {
		return
	}
	if reenable {
		s.dropConnectors(ctx, installID)
		return
	}
	var m Model
	if err := json.Unmarshal(pkg.Model, &m); err != nil {
		xlog.Warn("plugins: read the model of a package", "digest", pkg.Digest, "error", err)
		return
	}
	serversFor := func(ctx context.Context, principal string) ([]RemoteServer, error) {
		return s.serversFor(ctx, principal, installID, pkg.Digest, m)
	}
	if err := s.conns.ResyncPluginConnectors(ctx, installID, m.Name, pkg.Digest, serversFor); err != nil {
		xlog.Warn("plugins: update the connectors of an install", "install", installID, "error", err)
	}
}
