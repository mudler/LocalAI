//go:build !windows

package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	httpapi "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/tests/addons/foundation/cluster"
	"github.com/mudler/xlog"
	"gopkg.in/yaml.v3"
)

func main() {
	mockBackend := flag.String("mock-backend", "", "path to mock-backend binary")
	port := flag.Int("port", 8089, "port to listen on (0 selects an available port)")
	portFile := flag.String("port-file", "", "file to receive the bound TCP port")
	host := flag.String("host", "127.0.0.1", "host/address to bind on (use 0.0.0.0 to expose on the network)")
	// piiYAML lets a test inject a per-model `pii:` block into the
	// auto-generated mock-model.yaml. Used by the middleware end-to-end
	// verification (and any future test that wants to exercise per-model
	// gating without bringing up a real backend). The argument is the
	// body of the pii: block — the leading "pii:\n  " is added here.
	piiYAML := flag.String("pii-yaml", "", "optional pii: block to merge into mock-model.yaml")
	// extraModels accepts repeatable name=yaml pairs that get written
	// as additional model files. Used by the routing E2E to seed
	// candidate models a router model can dispatch to.
	extraModelFlag := flag.String("extra-model", "", "extra model YAML, formatted as 'name|<full yaml body>'. Repeatable via comma-then-pipe? — for the router test we ship a single big string with embedded newlines.")
	// routerYAML appends a `router:` block to mock-model.yaml. Used by
	// the routing E2E to turn mock-model into a smart-router that
	// dispatches to extra-models.
	routerYAML := flag.String("router-yaml", "", "optional router: block to merge into mock-model.yaml")
	// addonsFixture turns on authentication and a real add-on owner and
	// installs the packages of that directory (see addons_fixture.go).
	addonsFixtureDir := flag.String("addons-fixture", "", "directory of add-on UI fixture packages; enables auth and a real add-on owner")
	addonExecutable := flag.String("addon-executable", "", "protocol fixture executable placed in every fixture package")
	fixtureOut := flag.String("fixture-out", "", "file the seeded credentials are written to as JSON")
	localOwner := flag.Bool("addons-local-owner", false, "run the add-ons fixture without authentication, in local-owner mode (no named users, no sharing)")
	legacyKey := flag.String("fixture-legacy-key", "", "additional legacy API key for browser authentication tests")
	fixtureEnable := flag.String("fixture-enable", "", "comma separated id@version packages to install and enable at startup")
	// foundation runs this server as one instance of the foundation
	// acceptance cluster (see tests/addons/foundation/cluster).
	foundationPath := flag.String("foundation", "", "cluster.json of the add-ons foundation fixture; enables authentication and the add-on carrier")
	foundationRole := flag.String("foundation-role", "", "instance of the foundation cluster: owner, front-a or front-b")
	librarySources := flag.Bool("library-sources", false, "start like a normal install for the library sources: default galleries and default sources of every kind")
	sharedPagesFixture := flag.Bool("shared-pages-fixture", false, "seed shared folders with pages for the shared pages specs (see shared_fixture.go)")
	disableGallery := flag.Bool("disable-gallery", false, "start with the gallery endpoints off, as --disable-gallery-endpoint does")
	flag.Parse()

	if *mockBackend == "" {
		fmt.Fprintln(os.Stderr, "error: --mock-backend is required")
		os.Exit(1)
	}

	// Resolve to absolute path
	absBackend, err := filepath.Abs(*mockBackend)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error resolving mock-backend path: %v\n", err)
		os.Exit(1)
	}
	if _, err := os.Stat(absBackend); err != nil {
		fmt.Fprintf(os.Stderr, "mock-backend not found at %s: %v\n", absBackend, err)
		os.Exit(1)
	}

	// Create temp dirs. A foundation instance keeps its state in the cluster
	// directory, which survives a restart of the process.
	var found *cluster.Config
	var tmpDir string
	if *foundationPath != "" {
		found, err = cluster.Load(*foundationPath)
		if err != nil || found.Nodes[*foundationRole].Dir == "" {
			fmt.Fprintf(os.Stderr, "error loading the foundation cluster for %q: %v\n", *foundationRole, err)
			os.Exit(1)
		}
		tmpDir = found.StateDir(*foundationRole)
		if err := os.MkdirAll(tmpDir, 0o750); err != nil {
			fmt.Fprintf(os.Stderr, "error creating the foundation state dir: %v\n", err)
			os.Exit(1)
		}
	} else {
		tmpDir, err = os.MkdirTemp("", "ui-e2e-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error creating temp dir: %v\n", err)
			os.Exit(1)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
	}

	modelsPath := filepath.Join(tmpDir, "models")
	backendsPath := filepath.Join(tmpDir, "backends")
	generatedDir := filepath.Join(tmpDir, "generated")
	dataDir := filepath.Join(tmpDir, "data")
	for _, d := range []string{modelsPath, backendsPath, generatedDir, dataDir} {
		if err := os.MkdirAll(d, 0750); err != nil {
			fmt.Fprintf(os.Stderr, "error creating dir %s: %v\n", d, err)
			os.Exit(1)
		}
	}

	// Write mock-model config
	modelConfig := map[string]any{
		"name":    "mock-model",
		"backend": "mock-backend",
		// A chat reports the window of the model, and the tool schemas of a
		// chat no longer fit in the default one.
		"context_size": 32768,
		"parameters": map[string]any{
			"model": "mock-model.bin",
		},
	}
	configYAML, err := yaml.Marshal(modelConfig)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error marshaling config: %v\n", err)
		os.Exit(1)
	}
	body := configYAML
	if *piiYAML != "" {
		body = append(body, []byte("pii:\n  "+*piiYAML+"\n")...)
	}
	if *routerYAML != "" {
		body = append(body, []byte("router:\n  "+*routerYAML+"\n")...)
	}
	if err := os.WriteFile(filepath.Join(modelsPath, "mock-model.yaml"), body, 0600); err != nil {
		fmt.Fprintf(os.Stderr, "error writing config: %v\n", err)
		os.Exit(1)
	}

	if *extraModelFlag != "" {
		// extra-model format: "name|<yaml body>". The yaml body is
		// inlined verbatim — caller controls indentation. Single name
		// per flag invocation; multi-flag is fine because flag.String
		// only keeps the last but the test passes only one.
		parts := strings.SplitN(*extraModelFlag, "|", 2)
		if len(parts) == 2 {
			extraPath := filepath.Join(modelsPath, parts[0]+".yaml")
			if err := os.WriteFile(extraPath, []byte(parts[1]), 0600); err != nil {
				fmt.Fprintf(os.Stderr, "error writing extra model: %v\n", err)
				os.Exit(1)
			}
		}
	}

	// Set up system state
	systemState, err := system.GetSystemState(
		system.WithModelPath(modelsPath),
		system.WithBackendPath(backendsPath),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error getting system state: %v\n", err)
		os.Exit(1)
	}

	// Create application
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	appOptions := []config.AppOption{
		config.WithContext(ctx),
		config.WithSystemState(systemState),
		config.WithDebug(true),
		config.WithDataPath(dataDir),
		config.WithDynamicConfigDir(dataDir),
		config.WithGeneratedContentDir(generatedDir),
		// The mock model calls the first tool it is offered, which is the
		// built-in bash: with the default "ask" (no accounts) every turn would
		// wait for a card nobody answers. The UI specs stub the host commands.
		config.WithChatsHostExec("off"),
		// The specs that test a reverse proxy mount send X-Forwarded-Prefix
		// from the browser, which reaches the server over loopback. The host
		// believes the header only from a trusted proxy.
		config.WithTrustedProxies("127.0.0.1/32,::1/128"),
		config.EnableTracing,
		config.EnableBackendLogging,
	}
	if *legacyKey != "" {
		appOptions = append(appOptions, config.WithApiKeys([]string{*legacyKey}))
	}
	if *disableGallery {
		appOptions = append(appOptions, config.DisableGalleryEndpoint)
	}
	var fixture *addonsFixture
	if *addonsFixtureDir != "" {
		fixture, err = newAddonsFixture(*addonsFixtureDir, *addonExecutable, dataDir, *localOwner)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error preparing the add-ons fixture: %v\n", err)
			os.Exit(1)
		}
		defer fixture.close()
		appOptions = append(appOptions, fixture.options(dataDir)...)
	}
	if found != nil {
		opts, err := found.AppOptions(*foundationRole)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error preparing the foundation cluster: %v\n", err)
			os.Exit(1)
		}
		appOptions = append(appOptions, opts...)
	}
	if *librarySources {
		// The start of a normal install: the shipped default galleries and, in
		// the store the library routes read, the default sources of the three
		// kinds. It stays off by default so the other specs never reach for a
		// remote gallery.
		// Add-ons are on, with no package installed, so the Add-ons page and
		// its Libraries tab exist.
		owner, err := localOwnerAddons(dataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error preparing the add-on owner: %v\n", err)
			os.Exit(1)
		}
		appOptions = append(appOptions,
			config.WithStringGalleries(config.DefaultGalleriesJSON),
			config.WithBackendGalleries(config.DefaultBackendGalleriesJSON),
			config.WithAddons(owner),
			library.Option(dataDir, true, false, true))
	}
	app, err := application.New(appOptions...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error creating application: %v\n", err)
		os.Exit(1)
	}
	if fixture != nil {
		var enable []string
		for _, spec := range strings.Split(*fixtureEnable, ",") {
			if spec = strings.TrimSpace(spec); spec != "" {
				enable = append(enable, spec)
			}
		}
		if err := fixture.seed(ctx, app, *fixtureOut, enable); err != nil {
			fmt.Fprintf(os.Stderr, "error seeding the add-ons fixture: %v\n", err)
			os.Exit(1)
		}
	}

	if found != nil && *foundationRole == cluster.Owner {
		if err := found.Seed(ctx, app); err != nil {
			fmt.Fprintf(os.Stderr, "error seeding the foundation cluster: %v\n", err)
			os.Exit(1)
		}
		control, err := found.ControlServer(app)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error starting the foundation control server: %v\n", err)
			os.Exit(1)
		}
		defer func() { _ = control.Close() }()
	}

	if *sharedPagesFixture {
		if err := seedSharedPages(ctx, app); err != nil {
			fmt.Fprintf(os.Stderr, "error seeding the shared pages fixture: %v\n", err)
			os.Exit(1)
		}
	}

	// Register mock backend
	app.ModelLoader().SetExternalBackend("mock-backend", absBackend)

	// Create HTTP server
	e, err := httpapi.API(app)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error creating HTTP API: %v\n", err)
		os.Exit(1)
	}

	// Start server
	addr := fmt.Sprintf("%s:%d", *host, *port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		xlog.Error("server error", "error", err)
		os.Exit(1)
	}
	// Echo serves the same socket whose port the fixture receives.
	e.Listener = listener
	if *portFile != "" {
		portLine := fmt.Sprintf("%d\n", listener.Addr().(*net.TCPAddr).Port)
		if err := os.WriteFile(*portFile, []byte(portLine), 0o600); err != nil {
			xlog.Error("writing bound port", "error", err)
			os.Exit(1)
		}
	}
	go func() {
		if err := e.Start(addr); err != nil && err != http.ErrServerClosed {
			xlog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	fmt.Printf("UI test server listening on http://%s\n", listener.Addr())

	// Wait for signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\nShutting down...")
	cancel()
	_ = e.Close()
}
