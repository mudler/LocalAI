// SPDX-License-Identifier: MIT
package apps

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("reminder sources in the apps list", func() {
	It("marks an add-on whose event names the people to remind", func() {
		s := Snapshot{AddonID: "notes", Installed: true, Enabled: true}
		Expect(Build([]Snapshot{s}, false)[0].Reminders).To(BeFalse())
		s.Receipt.Manifest.Capabilities.Events = []contract.EventDeclaration{{Type: "notes.note.updated", Recipients: "people"}}
		Expect(Build([]Snapshot{s}, false)[0].Reminders).To(BeTrue())
	})
})
