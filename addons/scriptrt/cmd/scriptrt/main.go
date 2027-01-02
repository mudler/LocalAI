// SPDX-License-Identifier: MIT

// Command scriptrt is the script host of LocalAI add-ons. It is a normal
// add-on executable that speaks the add-on protocol and runs the JavaScript
// of the package (script/main.js) in a goja VM with a small, fixed set of
// bindings. Started by the host with --localai-addon-v1 it serves tools;
// started by a person or a build step it answers --describe and --check.
package main

import (
	"fmt"
	"os"

	"github.com/mudler/LocalAI/addons/scriptrt/internal/script"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

func main() {
	os.Exit(run(os.Args, os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	if len(args) >= 2 && (args[1] == "--describe" || args[1] == "--check") {
		dir := "."
		if len(args) == 3 {
			dir = args[2]
		} else if len(args) > 3 {
			fmt.Fprintln(stderr, "usage: scriptrt --describe|--check [dir]")
			return 2
		}
		return cli(args[1], dir, stdout, stderr)
	}
	return protocol.Run(args, func(s protocol.Startup) contract.Runtime {
		pkg, err := script.Load(".")
		if err != nil {
			fmt.Fprintln(stderr, "scriptrt:", err)
			os.Exit(4)
		}
		script.StartMemoryWatchdog(script.DefaultMemoryCeiling, func() { os.Exit(7) })
		return script.NewRuntime(pkg, s.DataDir, script.DefaultLimits())
	})
}

func cli(mode, dir string, stdout, stderr *os.File) int {
	pkg, err := script.Load(dir)
	if err != nil {
		fmt.Fprintln(stderr, "scriptrt:", err)
		return 1
	}
	if mode == "--describe" {
		b, err := pkg.Manifest()
		if err != nil {
			fmt.Fprintln(stderr, "scriptrt:", err)
			return 1
		}
		_, _ = stdout.Write(append(b, '\n'))
		return 0
	}
	report, err := pkg.Check(script.DefaultLimits())
	fmt.Fprint(stdout, report)
	if err != nil {
		fmt.Fprintln(stderr, "scriptrt:", err)
		return 1
	}
	return 0
}
