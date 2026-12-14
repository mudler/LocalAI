// SPDX-License-Identifier: MIT
package portable

import (
	"github.com/mudler/LocalAI/addons/home-assistant/internal/policy"
	. "github.com/onsi/gomega"
)

func Check(write bool, dir string) {

	s := policy.Open(dir)
	p := policy.Policy{ExcludeDomains: []string{"camera"}}
	if write {
		_, err := s.Save(p)
		Expect(err).NotTo(HaveOccurred())
		return
	}
	got, err := s.Load()
	Expect(err).NotTo(HaveOccurred())
	Expect(got.ExcludeDomains).To(ContainElement("camera"))

}
