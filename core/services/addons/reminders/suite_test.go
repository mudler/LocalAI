// SPDX-License-Identifier: MIT
package reminders_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestReminders(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Add-on reminders suite")
}
