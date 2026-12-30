package main

// llama-cpp-omni is the LocalAI backend for MiniCPM-o. It runs the
// llama-omni-server of the llama.cpp-omni fork
// (https://github.com/tc-mb/llama.cpp-omni) on a loopback port and speaks
// its /backend WebSocket protocol: chat requests are turn-based sessions,
// realtime streams are full-duplex sessions.

import (
	"flag"
	"os"
	"os/signal"
	"syscall"

	grpc "github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/xlog"
	"golang.org/x/term"
)

var addr = flag.String("addr", "localhost:50051", "the address to listen on")

func main() {
	format := os.Getenv("LOCALAI_LOG_FORMAT")
	if format == "" && !term.IsTerminal(int(os.Stdout.Fd())) {
		format = xlog.TextFormat
	}
	xlog.SetLogger(xlog.NewLogger(xlog.LogLevel(os.Getenv("LOCALAI_LOG_LEVEL")), format))
	flag.Parse()

	b := NewOmni()
	// LocalAI stops a backend with SIGTERM: stop the server first, so no
	// model stays loaded behind it. On Linux the server also dies with the
	// backend (pkg/sidecar sets PDEATHSIG).
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		_ = b.Free()
		os.Exit(0)
	}()

	if err := grpc.StartServer(*addr, b); err != nil {
		panic(err)
	}
}
