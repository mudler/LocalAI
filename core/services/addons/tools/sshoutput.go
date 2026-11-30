package tools

import "encoding/json"

// Size the actual serialized tool card, not the pre-escaped stream lengths.
// Keep status and publication facts before giving either preview space.
func fitSSHReceipt(result *ToolResult, payload json.RawMessage) {
	var doc struct {
		Source    string         `json:"source"`
		Untrusted bool           `json:"untrusted"`
		Data      map[string]any `json:"data"`
	}
	if json.Unmarshal(payload, &doc) != nil || doc.Data == nil {
		result.Applied.Result = nil
		return
	}
	doc.Untrusted = true
	ref := result.Applied
	ref.Summary = nil
	ref.Result = payload
	if len(result.JSON()) <= 2048 {
		return
	}
	d := doc.Data
	delete(d, "command")
	delete(d, "host")
	out, _ := d["stdout"].(string)
	stderr, _ := d["stderr"].(string)
	a, b := []rune(out), []rune(stderr)
	prior := []bool{d["stdoutTruncated"] == true, d["stderrTruncated"] == true}
	fit := func(n int) bool {
		for i, k := range []string{"stdout", "stderr"} {
			text := [][]rune{a, b}[i]
			if _, ok := d[k]; ok {
				d[k] = string(text[:min(n, len(text))])
				d[k+"Truncated"] = prior[i] || n < len(text)
			}
		}
		ref.Result, _ = json.Marshal(doc)
		return len(result.JSON()) <= 2048
	}
	lo, hi := 0, max(len(a), len(b))
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fit(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	fit(lo)
}

// HeldSSHResult formats a messaging confirmation with the same serialized
// budget and untrusted-data envelope as an immediate SSH tool call.
func HeldSSHResult(id string, payload json.RawMessage) string {
	r := ToolResult{Kind: ResultApplied, Tool: ToolName("ssh", "run"), Applied: &AppliedRef{ID: id, AddonID: "ssh", Action: "write"}}
	fitSSHReceipt(&r, payload)
	if r.Applied.Result == nil {
		return ""
	}
	return r.JSON()
}
