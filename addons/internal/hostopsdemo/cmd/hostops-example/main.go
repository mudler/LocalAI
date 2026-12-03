// SPDX-License-Identifier: MIT

// Command hostops-example is the reference add-on of the delegated host
// operations. The owner starts it with "--localai-addon-v1".
package main

import (
	"os"

	"github.com/mudler/LocalAI/addons/internal/hostopsdemo"
)

func main() {
	os.Exit(hostopsdemo.Run(os.Args))
}
