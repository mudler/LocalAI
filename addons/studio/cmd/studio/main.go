// SPDX-License-Identifier: MIT

// Command studio is the executable of the Studio add-on. The Studio itself
// works in the browser, through the SDK and the core API; the executable keeps
// the history of each owner in a SQLite file of its data directory, so the
// history follows that person to other browsers. It talks to no network.
package main

import (
	"os"
	"path/filepath"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
	"github.com/mudler/LocalAI/addons/studio/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

func main() {
	os.Exit(protocol.Run(os.Args, func(s protocol.Startup) contract.Runtime {
		st, err := store.Open(filepath.Join(s.DataDir, "history"))
		if err != nil {
			// A runtime that cannot open its file would answer nothing useful;
			// stop, and let the owner report that the add-on failed to start.
			xlog.Error("studio: cannot open the history file", "error", err)
			os.Exit(7)
		}
		return tools.New(st)
	}))
}
