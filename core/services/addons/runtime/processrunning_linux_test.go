//go:build linux

// SPDX-License-Identifier: MIT
package runtime

import (
	"os"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/gomega"
)

func processRunning(pid int) bool {
	b, e := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if os.IsNotExist(e) {
		return false
	}
	Expect(e).NotTo(HaveOccurred())
	fields := strings.Fields(string(b)[strings.LastIndex(string(b), ")")+1:])
	return fields[0] != "Z" && fields[0] != "X"
}

// startBudget is how long the specs wait for an add-on to become ready. A
// fixture starts in a few milliseconds on an idle machine, but under the load
// of a full `go test ./...` (many packages that build and run add-ons at
// once) a start took more than 300 ms and the specs failed at random. Only a
// spec that waits for a fixture which never gets ready pays the full budget.
const startBudget = 2 * time.Second
