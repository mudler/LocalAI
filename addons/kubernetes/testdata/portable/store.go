// SPDX-License-Identifier: MIT
package portable

import (
	"github.com/mudler/LocalAI/addons/kubernetes/internal/policy"
	. "github.com/onsi/gomega"
)

func Check(write bool, dir string) {

	s := policy.Open(dir)
	want := policy.Policy{Namespaces: []string{"testing"}}
	if write {
		_, err := s.SetDefault(want)
		Expect(err).NotTo(HaveOccurred())
		return
	}
	p, err := s.Get("https://a.example")
	Expect(err).NotTo(HaveOccurred())
	Expect(p.Namespaces).To(Equal(want.Namespaces))

}
