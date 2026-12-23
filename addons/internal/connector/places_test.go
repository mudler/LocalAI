// SPDX-License-Identifier: MIT
package connector_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type listing struct {
	script
	places []contract.ConnectorPlace
	err    error
}

func (l *listing) Places(context.Context, string) ([]contract.ConnectorPlace, bool, error) {
	return l.places, false, l.err
}

var _ = Describe("the op places", func() {
	serve := func(p connector.Platform) contract.ConnectorResponse {
		out, err := connector.Serve(context.Background(), p, contract.ConnectorRequest{Op: contract.ConnectorOpPlaces, Kind: "chat", Token: "t"})
		Expect(err).NotTo(HaveOccurred())
		return out
	}

	It("answers a platform that cannot list with a typed refusal", func() {
		out := serve(&script{})
		Expect(out.Error).NotTo(BeNil())
		Expect(out.Error.Code).To(Equal(contract.ConnectorUnsupported))
	})

	It("drops what has no ID and cuts the list and the names to the bounds", func() {
		l := &listing{places: []contract.ConnectorPlace{{ID: "", Name: "no"}, {ID: strings.Repeat("x", contract.MaxConnectorPlaceID+1)}, {ID: "C0", Name: strings.Repeat("é", 500)}}}
		for i := range contract.MaxConnectorPlaces + 5 {
			l.places = append(l.places, contract.ConnectorPlace{ID: fmt.Sprintf("C%d", i+1)})
		}
		out := serve(l)
		Expect(out.Error).To(BeNil())
		Expect(out.Places).To(HaveLen(contract.MaxConnectorPlaces))
		Expect(out.Places[0].ID).To(Equal("C0"))
		Expect(len(out.Places[0].Name)).To(BeNumerically("<=", contract.MaxConnectorPlaceName))
		Expect(out.Truncated).To(BeTrue())
	})

	It("keeps what was listed beside a missing scope", func() {
		out := serve(&listing{places: []contract.ConnectorPlace{{ID: "C1"}}, err: &connector.MissingScope{Scope: "groups:read"}})
		Expect(out.Error.Code).To(Equal(contract.ConnectorMissingScope))
		Expect(out.Places).To(HaveLen(1))
	})

	It("names a missing scope", func() {
		out := serve(&listing{err: &connector.MissingScope{Scope: "channels:read"}})
		Expect(out.Error.Code).To(Equal(contract.ConnectorMissingScope))
		Expect(out.Error.Scope).To(Equal("channels:read"))
	})
})
