package application

import (
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/services/previousversions"
)

// PreviousVersions lists and uses the previous versions kept of the backends
// and the models.
func (a *Application) PreviousVersions() *previousversions.Service {
	return &previousversions.Service{
		Gallery: a.galleryService, Models: a.ModelUpgrader, Config: a.applicationConfig,
		OpStarted: func(kind, name, jobID string) {
			c := a.operationCache()
			switch {
			case c == nil:
			case kind == galleryop.ChangeBackend:
				c.SetBackend(name, jobID)
			default:
				c.Set(name, jobID)
			}
		},
		RefuseIfActive: func() error {
			if runs := a.UpgradeRuns(); runs != nil {
				return runs.RefuseIfActive()
			}
			return nil
		},
	}
}
