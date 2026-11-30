// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func TestImageWaitReadOnlyReportsTheWaitingCommand(t *testing.T) {
	r := &runtime{}
	key := imageWaitKey{"alice", "chat1", "waiting"}
	r.waits.Store(key, &contract.ImageWait{Profile: "media"})
	read := func(user, conv, op string) string {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"tool": contract.ImageWaitTool, "waitKey": op, "conversation": conv})
		res, err := r.Read(context.Background(), contract.Envelope{Request: contract.Request{OperationID: "read", Arguments: args}, Authority: contract.Authority{Actor: contract.Actor{UserID: user}}})
		if err != nil {
			t.Fatal(err)
		}
		var out struct{ Wait *contract.ImageWait }
		if err := json.Unmarshal(res.Payload, &out); err != nil {
			t.Fatal(err)
		}
		if out.Wait == nil {
			return ""
		}
		return out.Wait.Profile
	}
	if read("alice", "chat1", "waiting") != "media" || read("bob", "chat1", "waiting") != "" || read("alice", "chat2", "waiting") != "" || read("alice", "chat1", "other") != "" {
		t.Fatal("wrong image wait scope")
	}
	r.waits.Delete(key)
	if read("alice", "chat1", "waiting") != "" {
		t.Fatal("wait was not cleared")
	}
}
