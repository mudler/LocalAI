package model

import "encoding/json"

// MemoryFitFromLoadMetadata returns the "memory_fit" object of a LoadModel
// result's metadata (a JSON object), or nil when there is none. The llama.cpp
// backend puts there what its memory fit decided: layers on the GPUs, layers
// whose MoE experts stay in host memory, the context, and why the fit gave up.
func MemoryFitFromLoadMetadata(metadata []byte) []byte {
	return loadMetadataObject(metadata, "memory_fit")
}

// EngineDefaultsFromLoadMetadata returns the "engine_defaults" object of a
// LoadModel result's metadata, or nil when there is none. The llama.cpp
// backend puts there the devices the model is on (shared or separate memory,
// GPU generation) and what each switch of LocalAI's llama.cpp patches does on
// them, as the patches themselves report it.
func EngineDefaultsFromLoadMetadata(metadata []byte) []byte {
	return loadMetadataObject(metadata, "engine_defaults")
}

func loadMetadataObject(metadata []byte, key string) []byte {
	if len(metadata) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &fields); err != nil {
		return nil
	}
	report, ok := fields[key]
	if !ok || len(report) == 0 || string(report) == "null" {
		return nil
	}
	return report
}
