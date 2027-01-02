// SPDX-License-Identifier: MIT

package script

import "github.com/dlclark/regexp2/v2"

// goja runs most regular expressions on regexp2, a backtracking engine that
// does not look at the VM interrupt. A pattern such as /(a+)+$/ would hold a
// call for ever. regexp2 has its own match timeout, so bound every match by
// the wall clock of a call.
func init() {
	regexp2.DefaultMatchTimeout = DefaultLimits().Timeout
}
