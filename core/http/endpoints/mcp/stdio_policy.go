// SPDX-License-Identifier: MIT
package mcp

import (
	"sync/atomic"
)

// stdioPolicy is asked before a stdio MCP server starts. It returns nil when
// the server may start, or the reason it may not. Nil policy: always allowed
// (a process that sets no policy, such as a test, starts what it is given).
var stdioPolicy atomic.Pointer[func() error]

// SetStdioPolicy sets the check that runs before every stdio MCP server
// starts, including a session that is already live: the setting mcp_stdio can
// change at any time, and a live command must stop when it turns off. It reads
// the setting at each call, so a change applies at the next tool call.
func SetStdioPolicy(f func() error) {
	if f == nil {
		stdioPolicy.Store(nil)
		return
	}
	stdioPolicy.Store(&f)
}

// stdioRefusal is why a stdio server may not run now, or nil.
func stdioRefusal() error {
	if f := stdioPolicy.Load(); f != nil {
		return (*f)()
	}
	return nil
}
