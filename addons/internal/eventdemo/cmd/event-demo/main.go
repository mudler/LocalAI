// SPDX-License-Identifier: MIT

// Command event-demo is the made-up add-on of the typed events tests. It is
// never shipped. The host starts it with "--localai-addon-v1".
package main

import (
	"os"

	"github.com/mudler/LocalAI/addons/internal/eventdemo"
)

func main() {
	os.Exit(eventdemo.Run(os.Args))
}
