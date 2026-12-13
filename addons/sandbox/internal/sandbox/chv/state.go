package chv

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/workspace"

	"github.com/mudler/LocalAI/pkg/addons/sdk/atomicfile"
)

// state is state.json of a session folder.
type state struct {
	View      workspace.View     `json:"view"`
	Actor     workspace.Actor    `json:"actor"`
	Base      int64              `json:"base"`
	Own       []int64            `json:"own"`
	Index     sandbox.UpperIndex `json:"index"`
	Image     string             `json:"image"`
	CPUs      int                `json:"cpus"`
	Memory    int64              `json:"memory"`
	Disk      int64              `json:"disk"`
	Ports     []int              `json:"ports"`
	Suspended bool               `json:"suspended"`
	// Epoch counts the resumes of the folder. A handle owns the folder only
	// while its own epoch is the one in state.json.
	Epoch int64 `json:"epoch"`
	// Shared is set for a sandbox whose lower tree is a base that it shares
	// with others: the machine then has a second share, the layer above the
	// base (dir/delta). The mode is chosen when the sandbox is made.
	Shared *sharedbase.Base `json:"shared,omitempty"`
}

func (s state) save(dir string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, "state.json"), b, 0o600)
}

func loadState(dir string) (state, error) {
	var s state
	b, err := os.ReadFile(filepath.Join(dir, "state.json")) // #nosec G304 -- a path the add-on builds under its own data or state folder
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}
