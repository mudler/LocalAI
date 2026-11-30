package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFitSSHReceipt(t *testing.T) {
	for _, out := range []string{strings.Repeat("q", 700), strings.Repeat("\x00<&🌱", 4000)} {
		p, _ := json.Marshal(map[string]any{"untrusted": true, "data": map[string]any{"stdout": out, "exitCode": 7, "stdoutSavedBytes": len(out), "stdoutPath": "/workspace/output/fixture/stdout.txt"}})
		r := ToolResult{Kind: ResultApplied, Tool: ToolName("ssh", "run"), Applied: &AppliedRef{ID: "op", AddonID: "ssh"}}
		fitSSHReceipt(&r, p)
		if len(r.JSON()) > 2048 || !json.Valid([]byte(r.JSON())) {
			t.Fatal("invalid or oversized card")
		}
		var d struct {
			Data struct {
				ExitCode, StdoutSavedBytes int
				StdoutPath, Stdout         string
			}
		}
		if json.Unmarshal(r.Applied.Result, &d) != nil || d.Data.ExitCode != 7 || d.Data.StdoutPath == "" || d.Data.StdoutSavedBytes != len(out) || !strings.HasPrefix(out, d.Data.Stdout) {
			t.Fatal("missing metadata")
		}
		if len(out) == 700 && d.Data.Stdout != out {
			t.Fatal("complete output fit but was cut")
		}
	}
}
