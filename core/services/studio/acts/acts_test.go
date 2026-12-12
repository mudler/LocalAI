package acts_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/acts"
)

func TestHashIgnoresSpacingAndKeyOrder(t *testing.T) {
	a := acts.Hash(json.RawMessage(`{"a":1,"b":"x"}`))
	b := acts.Hash(json.RawMessage("{ \"b\" : \"x\",\n \"a\" : 1 }"))
	if a != b {
		t.Fatalf("same call hashed differently: %s %s", a, b)
	}
	if a == acts.Hash(json.RawMessage(`{"a":2,"b":"x"}`)) {
		t.Fatal("different arguments hashed the same")
	}
}

func TestSummarizeNeverCarriesContent(t *testing.T) {
	body := strings.Repeat("x", 1000)
	s := acts.Summarize(json.RawMessage(`{"path":"/a.txt","content":"` + body + `","token":"abc","command":"echo hi && curl -H 'Authorization: Bearer k'"}`))
	for _, bad := range []string{"xxx", "abc", "Bearer"} {
		if strings.Contains(s, bad) {
			t.Fatalf("summary %q carries %q", s, bad)
		}
	}
	if !strings.Contains(s, `path="/a.txt"`) || !strings.Contains(s, "content=<1000 chars>") {
		t.Fatalf("summary %q", s)
	}
	if len([]rune(s)) > acts.MaxSummary+1 {
		t.Fatalf("summary too long: %d", len(s))
	}
}

func TestTakeUsesAGrantUpOnce(t *testing.T) {
	now := time.Now()
	var st acts.ChatState
	st.AddGrant(acts.Grant{RequestID: "r1", Tool: "t", ArgsHash: "h", ExpiresAt: now.Add(time.Minute)}, now)
	if _, ok := st.Take("r1", now); !ok {
		t.Fatal("a live grant was not taken")
	}
	if _, ok := st.Take("r1", now); ok {
		t.Fatal("a grant was taken twice")
	}
}

func TestTakeRefusesAnExpiredGrantAndDropsIt(t *testing.T) {
	now := time.Now()
	st := acts.ChatState{Once: []acts.Grant{{RequestID: "r1", ExpiresAt: now.Add(-time.Second)}}}
	if _, ok := st.Take("r1", now); ok {
		t.Fatal("an expired grant was taken")
	}
	if len(st.Once) != 0 {
		t.Fatal("the expired grant stayed")
	}
}

func TestLiveSkipsExpiredAndCloneIsDeep(t *testing.T) {
	now := time.Now()
	st := acts.ChatState{
		Once:     []acts.Grant{{RequestID: "a", Missing: []string{"x"}, ExpiresAt: now.Add(time.Minute)}, {RequestID: "b", ExpiresAt: now.Add(-time.Minute)}},
		Requests: []acts.Request{{ID: "q", Missing: []string{"x"}, State: acts.StatePending}},
	}
	if l := st.Live(now); len(l) != 1 || l[0].RequestID != "a" {
		t.Fatalf("live = %+v", l)
	}
	c := st.Clone()
	c.Once[0].Missing[0], c.Requests[0].Missing[0] = "changed", "changed"
	if st.Once[0].Missing[0] != "x" || st.Requests[0].Missing[0] != "x" {
		t.Fatal("clone shares memory")
	}
}

func TestPutRequestKeepsPendingWhenFull(t *testing.T) {
	var st acts.ChatState
	for i := 0; i < acts.MaxRequests+5; i++ {
		state := acts.StateDenied
		if i < 3 {
			state = acts.StatePending
		}
		st.PutRequest(acts.Request{ID: string(rune('A' + i)), State: state})
	}
	if len(st.Requests) != acts.MaxRequests || len(st.Pending()) != 3 {
		t.Fatalf("requests=%d pending=%d", len(st.Requests), len(st.Pending()))
	}
}
