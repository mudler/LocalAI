// SPDX-License-Identifier: MIT
package egress

// RedirectGitFixture changes only the final socket port, after authorization.
// This setter is not present in the add-on binary.
func RedirectGitFixture(p *Proxy, sshPort func() int, httpPort int) {
	p.testDialPort = func(a CheckArgs) int {
		if a.Host == "git.test" {
			switch a.Port {
			case 22:
				return sshPort()
			case 25:
				return httpPort
			}
		}
		return a.Port
	}
}
