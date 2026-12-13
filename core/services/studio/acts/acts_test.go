package acts_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/acts"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestActs(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Acts Suite")
}

var _ = Describe("Action approvals", func() {
	It("hashes arguments independently of whitespace and key order", func() {
		a := acts.Hash(json.RawMessage(`{"a":1,"b":"x"}`))
		b := acts.Hash(json.RawMessage("{ \"b\" : \"x\",\n \"a\" : 1 }"))
		Expect(a).To(Equal(b))
		Expect(a).NotTo(Equal(acts.Hash(json.RawMessage(`{"a":2,"b":"x"}`))))
	})

	It("bounds summaries and hides content and credentials", func() {
		body := strings.Repeat("x", 1000)
		s := acts.Summarize(json.RawMessage(`{"path":"/a.txt","content":"` + body + `","token":"abc","command":"echo hi && curl -H 'Authorization: Bearer k'"}`))
		for _, bad := range []string{"xxx", "abc", "Bearer"} {
			Expect(s).NotTo(ContainSubstring(bad))
		}
		Expect(s).To(ContainSubstring(`path="/a.txt"`))
		Expect(s).To(ContainSubstring("content=<1000 chars>"))
		Expect(len([]rune(s))).To(BeNumerically("<=", acts.MaxSummary+1))
	})

	It("consumes a live grant only once", func() {
		now := time.Now()
		var st acts.ChatState
		st.AddGrant(acts.Grant{RequestID: "r1", Tool: "t", ArgsHash: "h", ExpiresAt: now.Add(time.Minute)}, now)
		_, ok := st.Take("r1", now)
		Expect(ok).To(BeTrue())
		_, ok = st.Take("r1", now)
		Expect(ok).To(BeFalse())
	})

	It("rejects and removes expired grants", func() {
		now := time.Now()
		st := acts.ChatState{Once: []acts.Grant{{RequestID: "r1", ExpiresAt: now.Add(-time.Second)}}}
		_, ok := st.Take("r1", now)
		Expect(ok).To(BeFalse())
		Expect(st.Once).To(BeEmpty())
	})

	It("skips expired grants and copies nested slices when cloning", func() {
		now := time.Now()
		st := acts.ChatState{
			Once:     []acts.Grant{{RequestID: "a", Missing: []string{"x"}, ExpiresAt: now.Add(time.Minute)}, {RequestID: "b", ExpiresAt: now.Add(-time.Minute)}},
			Requests: []acts.Request{{ID: "q", Missing: []string{"x"}, State: acts.StatePending}},
		}
		live := st.Live(now)
		Expect(live).To(HaveLen(1))
		Expect(live[0].RequestID).To(Equal("a"))
		c := st.Clone()
		c.Once[0].Missing[0], c.Requests[0].Missing[0] = "changed", "changed"
		Expect(st.Once[0].Missing).To(Equal([]string{"x"}))
		Expect(st.Requests[0].Missing).To(Equal([]string{"x"}))
	})

	It("keeps pending requests when the history fills up", func() {
		var st acts.ChatState
		for i := 0; i < acts.MaxRequests+5; i++ {
			state := acts.StateDenied
			if i < 3 {
				state = acts.StatePending
			}
			st.PutRequest(acts.Request{ID: string(rune('A' + i)), State: state})
		}
		Expect(st.Requests).To(HaveLen(acts.MaxRequests))
		Expect(st.Pending()).To(HaveLen(3))
	})
})
