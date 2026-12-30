package worker

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"time"
)

// EmbeddedSettings is what a server gives to the worker that it runs with
// Serve.
type EmbeddedSettings struct {
	// FrontendURL is the base URL of the instance to join.
	FrontendURL string
	// JoinToken is the join token of the first registration. It is empty
	// after that: the worker keeps its own credential in its state directory.
	JoinToken string
	// NodeName is the name of the node on the frontend.
	NodeName string
	// Root is the directory of the worker, under the data path of the
	// server. Its models, staging files, cache, own credential and process
	// ledger go under it, apart from the files of the server.
	Root string
	// BackendsPath and BackendsSystemPath are the ones of the server: a model
	// of the frontend runs on the backends that the server has.
	BackendsPath, BackendsSystemPath string
	// BackendGalleries is the JSON list of backend galleries of the server.
	BackendGalleries string
	// Labels are labels of the node, comma separated key=value.
	Labels string
	// MaxActiveBackends caps the models of the frontend loaded at once on
	// this machine. 0 is no cap.
	MaxActiveBackends int
	// VRAMBudget caps the GPU memory that the frontend may place models in,
	// such as "80%". Empty is no cap.
	VRAMBudget string
	// RequireBackendIntegrity, PreferDevelopmentBackends and
	// DisableBackendInstall are the ones of the server.
	RequireBackendIntegrity, PreferDevelopmentBackends, DisableBackendInstall bool
}

// Shutdown windows of a worker inside a server. They are shorter than those of
// the CLI worker, because the stop of the server waits for them.
const (
	embeddedShutdownAbortWait   = "10s"
	embeddedShutdownRequestWait = "10s"
	embeddedShutdownTimeout     = "20s"
	embeddedShutdownFlushWait   = "10s"
)

// NewEmbeddedConfig returns the configuration of a worker that a server runs
// with Serve. Fields that the settings do not name have the defaults of the
// flags of `local-ai worker`.
//
// The worker holds a websocket tunnel and nothing else, and has no address
// that another machine dials: its backends and its file server listen on
// loopback. The ports are chosen free at the call, because the server or
// another worker on the machine may hold the default ones.
func NewEmbeddedConfig(s EmbeddedSettings) (*Config, error) {
	if s.FrontendURL == "" {
		return nil, errors.New("the URL of the instance to join is empty")
	}
	if s.Root == "" {
		return nil, errors.New("the directory of the worker is empty")
	}
	httpPort, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	basePort, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		ServeAddr:                 net.JoinHostPort(loopbackHost, strconv.Itoa(basePort)),
		HTTPAddr:                  net.JoinHostPort(loopbackHost, strconv.Itoa(httpPort)),
		PromptCacheDisk:           true,
		BackendLogsPersist:        true,
		BackendLogsMaxSizeMB:      100,
		BackendLogsRetentionDays:  7,
		PreferDevelopmentBackends: s.PreferDevelopmentBackends,
		BackendsPath:              s.BackendsPath,
		BackendsSystemPath:        s.BackendsSystemPath,
		BackendGalleries:          s.BackendGalleries,
		Galleries:                 "[]",
		ModelsPath:                filepath.Join(s.Root, "models"),
		RequireBackendIntegrity:   s.RequireBackendIntegrity,
		DisableBackendInstall:     s.DisableBackendInstall,
		ReclaimInterval:           10 * time.Minute,
		ReclaimModelsEnabled:      true,
		RegisterTo:                s.FrontendURL,
		NodeName:                  s.NodeName,
		JoinToken:                 s.JoinToken,
		HeartbeatInterval:         "10s",
		ShutdownAbortWait:         embeddedShutdownAbortWait,
		ShutdownRequestWait:       embeddedShutdownRequestWait,
		ShutdownTimeout:           embeddedShutdownTimeout,
		ShutdownCacheFlushWait:    embeddedShutdownFlushWait,
		NodeLabels:                s.Labels,
		NodeWeight:                100,
		MaxReplicasPerModel:       1,
		VRAMBudget:                s.VRAMBudget,
		Routes:                    []string{string(RouteTunnel)},
	}
	if s.MaxActiveBackends > 0 {
		cfg.MaxActiveBackends = strconv.Itoa(s.MaxActiveBackends)
	}
	return cfg, nil
}

// freeLoopbackPort returns a TCP port on loopback that was free at the call.
func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return 0, fmt.Errorf("finding a free port for the worker: %w", err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}
