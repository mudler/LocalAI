package studio

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// A reply whose events are lost reads the transcript for the turn to answer
// with. It must not take one that was typed at the web UI.
var _ = Describe("the turn a reply answers with when its events are lost", func() {
	since := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	entry := func(turn int, web bool, after time.Duration) session.Entry {
		return session.Entry{Turn: turn, Role: session.RoleAssistant, Text: "x", WebOnly: web, At: since.Add(after)}
	}

	DescribeTable("leaves out the turns of the web page",
		func(entries []session.Entry, turn int, private bool) {
			got, web := latestForApp(entries, since)
			Expect([]any{got, web}).To(Equal([]any{turn, private}))
		},
		Entry("no transcript", []session.Entry(nil), 0, false),
		Entry("a sender's turn ran last", []session.Entry{entry(1, true, time.Second), entry(2, false, 2*time.Second)}, 0, false),
		Entry("typed work ran last, after a sender's turn", []session.Entry{entry(1, false, time.Second), entry(2, true, 2*time.Second)}, 1, true),
		Entry("typed work only", []session.Entry{entry(1, false, -time.Second), entry(2, true, time.Second)}, 0, true),
		Entry("a line outside a turn follows typed work", []session.Entry{entry(2, true, time.Second), {Turn: 2, Role: session.RoleAddon, At: since.Add(2 * time.Second), WebOnly: false}}, 2, true),
	)
})
