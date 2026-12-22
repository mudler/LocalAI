package application

import (
	"net/http"
	"testing"
)

func TestSharedTurnText(t *testing.T) {
	cases := []struct {
		name, body, want string
		status           int
	}{
		{"one user message", `{"messages":[{"role":"user","content":"hi"}]}`, "hi", 0},
		{"system and tools are dropped", `{"tools":[{}],"messages":[{"role":"system","content":"x"},{"role":"user","content":"hi"}]}`, "hi", 0},
		{"parts", `{"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url"},{"type":"text","text":"b"}]}]}`, "ab", 0},
		{"history", `{"messages":[{"role":"user","content":"q1"},{"role":"assistant","content":"a1"},{"role":"user","content":"q2"}]}`, "Earlier in this conversation:\nuser: q1\nassistant: a1\n\nNew message: q2", 0},
		{"no user", `{"messages":[{"role":"assistant","content":"a"}]}`, "", http.StatusBadRequest},
		{"not json", `[`, "", http.StatusBadRequest},
	}
	for _, c := range cases {
		got, status, _ := sharedTurnText([]byte(c.body))
		if got != c.want || status != c.status {
			t.Errorf("%s: got %q status %d, want %q status %d", c.name, got, status, c.want, c.status)
		}
	}
}
