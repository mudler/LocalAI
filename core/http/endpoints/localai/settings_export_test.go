package localai

import "github.com/mudler/LocalAI/core/config"

// OnSettingsPersisted replaces the hook that runs after a save has written the
// settings file, and returns a function that restores it.
func OnSettingsPersisted(f func(*config.ApplicationConfig)) (restore func()) {
	prev := settingsPersisted
	settingsPersisted = f
	return func() { settingsPersisted = prev }
}
