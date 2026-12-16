// SPDX-License-Identifier: MIT
package portable

import (
	"github.com/mudler/LocalAI/addons/web/internal/settings"
	. "github.com/onsi/gomega"
)

func Check(write bool, dir string) {

	s, err := settings.Open(dir)
	Expect(err).NotTo(HaveOccurred())
	change := settings.Change{Keys: map[string]string{"brave": "synthetic-provider-key"}, Order: []string{"brave", "duckduckgo"}}
	if write {
		Expect(s.Apply(change)).To(Succeed())
		return
	}
	got, _ := s.Get()
	Expect(got.Keys).To(Equal(change.Keys))
	Expect(got.Order).To(Equal(change.Order))

}
