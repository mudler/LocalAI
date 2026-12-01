package model

import "encoding/json"

// MemoryFitFromLoadMetadata returns the "memory_fit" object of a LoadModel
// result's metadata (a JSON object), or nil when there is none. The llama.cpp
// backend puts there what its memory fit decided: layers on the GPUs, layers
// whose MoE experts stay in host memory, the context, and why the fit gave up.
func MemoryFitFromLoadMetadata(metadata []byte) []byte {
	if len(metadata) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &fields); err != nil {
		return nil
	}
	report, ok := fields["memory_fit"]
	if !ok || len(report) == 0 || string(report) == "null" {
		return nil
	}
	return report
}
