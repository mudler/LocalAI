package localaitools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/LocalAI/internal"
)

// Options control which tools the server registers and how the embedded
// skill prompts are surfaced.
type Options struct {
	// AdmitMutation applies the host's current write policy to in-process
	// calls. A remote client already passes through HTTP admission.
	AdmitMutation func() error

	// DisableMutating omits all tools that change server state. Used by the
	// "--read-only" flavour of the standalone stdio CLI. It also omits the client
	// tools that write files, spend compute to make something, or create or
	// delete data (generate_*, speak, embed, voice_profile create and delete, and
	// every projects action except list and get).
	DisableMutating bool

	// DisableClientFiles omits the client tools that read or write files
	// (everything but rerank and the list and delete actions of voice_profile).
	// The standalone server sets it when it has no files folder.
	DisableClientFiles bool

	// ServerName overrides the MCP server's advertised Implementation.Name.
	// Defaults to "localai-admin".
	ServerName string

	// ServerVersion overrides the advertised version. Defaults to the linked
	// internal.PrintableVersion().
	ServerVersion string
}

// NewServer builds an MCP server that exposes LocalAI's admin surface as
// tools, backed by the supplied LocalAIClient. The same server type is used
// in-process (paired in-memory transport) and out-of-process (stdio).
func NewServer(client LocalAIClient, opts Options) *mcp.Server {
	name := opts.ServerName
	if name == "" {
		name = DefaultServerName
	}
	version := opts.ServerVersion
	if version == "" {
		version = internal.PrintableVersion()
	}

	srv := mcp.NewServer(&mcp.Implementation{
		Name:    name,
		Version: version,
	}, &mcp.ServerOptions{
		Instructions: SystemPrompt(opts),
	})

	srv.AddReceivingMiddleware(actingUserMiddleware)
	if opts.AdmitMutation != nil {
		srv.AddReceivingMiddleware(mutationAdmission(opts.AdmitMutation))
	}

	registerModelTools(srv, client, opts)
	registerAliasTools(srv, client, opts)
	registerBackendTools(srv, client, opts)
	registerModelUpdateTools(srv, client, opts)
	registerPreviousVersionTools(srv, client, opts)
	registerUpgradeRunTools(srv, client, opts)
	registerConfigTools(srv, client, opts)
	registerSystemTools(srv, client, opts)
	registerSchedulingTools(srv, client, opts)
	registerStateTools(srv, client, opts)
	registerBrandingTools(srv, client, opts)
	registerPromptCacheTools(srv, client, opts)
	registerStorageTools(srv, client, opts)
	registerNodeStorageTools(srv, client, opts)
	registerSharedFolderTools(srv, client, opts)
	registerUserAddonTools(srv, client, opts)
	registerChatToolTools(srv, client, opts)
	registerChatEgressTools(srv, client, opts)
	registerUsageTools(srv, client, opts)
	registerPIITools(srv, client, opts)
	registerMiddlewareTools(srv, client, opts)
	registerFailoverTools(srv, client, opts)
	registerCarrierWeightTools(srv, client, opts)
	registerP2PTools(srv, client, opts)
	registerFederationTools(srv, client, opts)
	registerPluginTools(srv, client, opts)

	// The second group: inference for any user. Kept apart so a caller can
	// register or filter the two groups separately.
	registerClientTools(srv, client, opts)

	return srv
}
