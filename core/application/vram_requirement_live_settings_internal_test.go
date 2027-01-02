package application

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
)

func TestApplyLiveSettingsVRAMRequirementEviction(t *testing.T) {
	dir := t.TempDir()
	st, err := system.GetSystemState(
		system.WithModelPath(filepath.Join(dir, "models")),
		system.WithBackendPath(filepath.Join(dir, "backends")),
	)
	if err != nil {
		t.Fatalf("GetSystemState: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app, err := New(
		config.WithContext(ctx),
		config.WithSystemState(st),
		config.WithDynamicConfigDir(dir),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	on := true
	if _, err := app.ApplyLiveSettings(config.RuntimeSettings{VRAMRequirementEviction: &on}, app.CaptureLiveSettingsBaseline()); err != nil {
		t.Fatalf("ApplyLiveSettings(true): %v", err)
	}
	wd := app.ModelLoader().GetWatchDog()
	if wd == nil {
		t.Fatal("expected watchdog to be created when vram_requirement_eviction is enabled")
	}
	if !wd.GetVRAMRequirementEviction() {
		t.Fatal("expected watchdog vram_requirement_eviction to be true")
	}

	off := false
	if _, err := app.ApplyLiveSettings(config.RuntimeSettings{VRAMRequirementEviction: &off}, app.CaptureLiveSettingsBaseline()); err != nil {
		t.Fatalf("ApplyLiveSettings(false): %v", err)
	}
	if wd.GetVRAMRequirementEviction() {
		t.Fatal("expected existing watchdog vram_requirement_eviction to be set to false")
	}
}
