// SPDX-License-Identifier: MIT
package progress

import (
	"encoding/json"
	"testing"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestSnapshotsBelongToTheActorAndInvocation(t *testing.T) {
	var s Store
	env := contract.Envelope{Request: contract.Request{OperationID: "index"}, Authority: contract.Authority{Actor: contract.Actor{UserID: "alice"}}}
	report, finish := s.Begin(env)
	p := 40
	v := contract.ToolProgress{Message: "Indexing documents", Percent: &p}
	report(&v)
	p = 80
	read := func(user, invocation string) *contract.ToolProgress {
		t.Helper()
		env.Authority.Actor.UserID = user
		env.Request.Arguments, _ = json.Marshal(map[string]string{"tool": contract.ToolProgressTool, "invocation": invocation})
		out, err := s.Read(env)
		if err != nil {
			t.Fatal(err)
		}
		var snap struct{ Progress *contract.ToolProgress }
		if err = json.Unmarshal(out.Payload, &snap); err != nil {
			t.Fatal(err)
		}
		return snap.Progress
	}
	if p := read("alice", "index"); p == nil || p.Message != v.Message || *p.Percent != 40 {
		t.Fatal(p)
	}
	if read("bob", "index") != nil || read("alice", "other") != nil {
		t.Fatal("foreign progress")
	}
	report(nil)
	if read("alice", "index") != nil {
		t.Fatal("missing clear")
	}
	report(&v)
	finish()
	report(&v)
	if read("alice", "index") != nil {
		t.Fatal("late update after finish")
	}
}
