// SPDX-License-Identifier: MIT
package ncapi_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestNcapi(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Nextcloud add-on client")
}
