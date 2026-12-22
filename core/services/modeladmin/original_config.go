package modeladmin

import (
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/xlog"
)

// Reasons why a model has no original config to restore. They are part of the
// answer of GET /api/models/edit/:name, and the editor words them.
const (
	// OriginalNoRecord: the model has no gallery file, or one that records an
	// install from a config or a URL, not from a gallery entry.
	OriginalNoRecord = "no-record"
	// OriginalNoCopy: the gallery file has no copy of the config, because an
	// earlier release wrote it.
	OriginalNoCopy = "no-original"
	// OriginalUnreadable: the gallery file, its copy or the config on disk
	// does not parse.
	OriginalUnreadable = "unreadable"
)

// OriginalConfig returns the config of the gallery as of the install, or the
// last upgrade, of the model, without the edits that an upgrade kept. It is
// ready to be saved over current (the config on disk) with EditYAML: it
// carries the name the model has now, since saving the old one would rename
// the model back, and the operator state (OperatorStateKeys) of current, which
// an upgrade keeps too. Without an original it returns the reason instead.
func OriginalConfig(modelsPath, name string, current []byte) (original []byte, missing string) {
	sc, err := gallery.ReadSidecar(modelsPath, name)
	if errors.Is(err, gallery.ErrNoSidecar) {
		return nil, OriginalNoRecord
	}
	if err != nil {
		xlog.Warn("Could not read the original config of a model", "model", name, "error", err)
		return nil, OriginalUnreadable
	}
	if sc.IsV2() && sc.Origin == nil {
		return nil, OriginalNoRecord
	}
	if sc.Origin == nil || sc.Origin.ConfigYAML == "" {
		return nil, OriginalNoCopy
	}
	original, err = withNameAndState([]byte(sc.Origin.ConfigYAML), current, name)
	if err != nil {
		xlog.Warn("Could not read the original config of a model", "model", name, "error", err)
		return nil, OriginalUnreadable
	}
	return original, ""
}

func withNameAndState(original, current []byte, name string) ([]byte, error) {
	var config, disk map[string]any
	if err := yaml.Unmarshal(original, &config); err != nil {
		return nil, fmt.Errorf("parse the original config: %w", err)
	}
	if config == nil {
		return nil, errors.New("the original config is empty")
	}
	if err := yaml.Unmarshal(current, &disk); err != nil {
		return nil, fmt.Errorf("parse the config on disk: %w", err)
	}
	config["name"] = name
	for _, key := range OperatorStateKeys {
		if value, ok := disk[key]; ok {
			config[key] = value
		} else {
			delete(config, key)
		}
	}
	return yaml.Marshal(config)
}
