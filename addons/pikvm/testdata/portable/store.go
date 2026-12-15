// SPDX-License-Identifier: MIT
package portable

import (
	"github.com/mudler/LocalAI/addons/pikvm/internal/settings"
	. "github.com/onsi/gomega"
)

func Check(write bool, dir string) {

	s := settings.Open(dir)
	device := settings.Device{AllowTyping: true, MaxTypeChars: 500}
	if write {
		_, err := s.Set("https://a.example", device)
		Expect(err).NotTo(HaveOccurred())
		return
	}
	Expect(s.For("https://a.example")).To(Equal(device))

}
