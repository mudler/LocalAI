package cli

import (
	"github.com/mudler/LocalAI/core/cli/authcmd"
	"github.com/mudler/LocalAI/core/cli/benchmark"
	"github.com/mudler/LocalAI/core/cli/cluster"
	cliContext "github.com/mudler/LocalAI/core/cli/context"
)

var CLI struct {
	cliContext.Context `embed:""`
	Replication        ReplicationCMD    `cmd:"" help:"Protect LocalAI data, operate a replica and restore recovery points"`
	Benchmark          benchmark.Command `cmd:"" help:"Benchmark configured text models against a running LocalAI server"`
	Auth               authcmd.Command   `cmd:"" help:"Recover local accounts through direct database access"`

	Cluster         cluster.Command    `cmd:"" help:"Read or store the settings of a distributed cluster through a running frontend"`
	Run             RunCMD             `cmd:"" help:"Run LocalAI, this the default command if no other command is specified. Run 'local-ai run --help' for more information" default:"withargs"`
	Chat            ChatCMD            `cmd:"" help:"Run the built-in terminal agent against a LocalAI server"`
	Models          ModelsCMD          `cmd:"" help:"Manage LocalAI models and definitions"`
	Backends        BackendsCMD        `cmd:"" help:"Manage LocalAI backends and definitions"`
	Addons          AddonsCMD          `cmd:"" help:"Check an add-on zip file, upload it to a running server, or export a signed bundle"`
	Library         LibraryCMD         `cmd:"" help:"Manage the library sources LocalAI reads add-ons, backends and models from"`
	Plugins         PluginsCMD         `cmd:"" help:"Manage the plugins (Claude Code plugin format) of a running server. For the terminal agent's own plugins, see 'local-ai chat plugin'"`
	TTS             TTSCMD             `cmd:"" help:"Convert text to speech"`
	SoundGeneration SoundGenerationCMD `cmd:"" help:"Generates audio files from text or audio"`
	Transcript      TranscriptCMD      `cmd:"" help:"Convert audio to text"`
	Worker          WorkerGroup        `cmd:"" aliases:"p2p-worker" help:"Start a worker. With no subcommand it is the worker for distributed mode (generic, backend-agnostic); the subcommands are the standalone llama.cpp, MLX, vLLM and ds4 workers. p2p-worker is the old name"`
	P2P             P2PCMD             `cmd:"" name:"p2p" help:"Run a relay, manage relays and pair devices over P2P"`
	AgentWorker     AgentWorkerCMD     `cmd:"" name:"agent-worker" help:"Start a worker for distributed mode (serves MCP tool calls via NATS)"`
	Util            UtilCMD            `cmd:"" help:"Utility commands"`
	MCPServer       MCPServerCMD       `cmd:"" name:"mcp-server" help:"Run the LocalAI admin tool surface as a stdio MCP server (controls a remote LocalAI instance over HTTP)"`
	Completion      CompletionCMD      `cmd:"" help:"Generate shell completion scripts for bash, zsh, or fish"`
}
