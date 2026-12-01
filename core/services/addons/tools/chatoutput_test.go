package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
)

func TestFitOutputReceipt(t *testing.T) {
	for _, out := range []string{strings.Repeat("q", 700), strings.Repeat("\x00<&🌱", 4000)} {
		p, _ := json.Marshal(gateway.ChatOutputResult{Untrusted: true, Status: json.RawMessage(`{"rows":7}`), Files: []gateway.PublishedFile{{Name: "report.txt", Path: "/workspace/output/fixture/report.txt", State: "complete", SavedBytes: int64(len(out)), Preview: out}}})
		r := ToolResult{Kind: ResultApplied, Tool: ToolName("reports", "generate"), Applied: &AppliedRef{ID: "op", AddonID: "reports", ChatOutputs: true}}
		fitOutputReceipt(&r, p)
		var d gateway.ChatOutputResult
		if len(r.JSON()) > 2048 || json.Unmarshal(r.Applied.Result, &d) != nil || len(d.Files) != 1 {
			t.Fatal("bad card")
		}
		f := d.Files[0]
		if string(d.Status) != `{"rows":7}` || f.Path == "" || f.State != "complete" || !strings.HasPrefix(out, f.Preview) || f.PreviewTruncated != (len(f.Preview) < len(out)) {
			t.Fatal("lost publication facts")
		}
		if len(out) == 700 && f.Preview != out {
			t.Fatal("preview fit but was cut")
		}
	}
}
