// Package modelcollector lets the storage reclaim enforcer delete installed
// models. A model is one item: its weights, its projector files, the files
// its gallery entry declares and its YAML go together.
package modelcollector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/modelusage"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
)

// Options are what the collector needs from the rest of the application.
// Every function is optional except Configs and Delete.
type Options struct {
	// SystemState gives the models directory.
	SystemState *system.SystemState
	// Configs lists the installed models.
	Configs *config.ModelConfigLoader
	// Usage gives the last use of a model. Without it, the modification time
	// of the model configuration is not known and the model counts as used
	// now, so that it is the last to go.
	Usage modelusage.Tracker
	// Loaded lists the names of the models that are loaded now.
	Loaded func() []string
	// Busy reports that a model has an install, upgrade or delete in
	// progress.
	Busy func(name string) bool
	// Delete removes one model completely. It should be the gallery delete,
	// so that the configuration loader, the other frontends and the usage
	// record stay consistent.
	Delete func(name string) error
	// Now is the clock. The default is time.Now.
	Now func() time.Time
}

// Collector is the reclaim.Collector of the models category.
type Collector struct {
	o Options
}

var _ reclaim.Collector = (*Collector)(nil)

// New returns the models collector.
func New(o Options) *Collector {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Collector{o: o}
}

// Category is reclaim.CategoryModels.
func (c *Collector) Category() reclaim.Category { return reclaim.CategoryModels }

// DiskPath is the models directory.
func (c *Collector) DiskPath() string { return c.o.SystemState.Model.ModelsPath }

// Items lists the installed models with the size they free when deleted. A
// model is protected when it is loaded, pinned, or has an operation in
// progress.
func (c *Collector) Items(_ context.Context) ([]reclaim.Item, error) {
	if c.o.Configs == nil || c.o.SystemState == nil {
		return nil, fmt.Errorf("models collector is not wired to the model configurations")
	}
	var loaded []string
	if c.o.Loaded != nil {
		loaded = c.o.Loaded()
	}
	pinned := c.o.Configs.GetPinnedModelNames()

	configs := c.o.Configs.GetAllModelsConfigs()
	names := make([]string, 0, len(configs))
	for _, cfg := range configs {
		if cfg.Name != "" {
			names = append(names, cfg.Name)
		}
	}
	// One pass over the models directory sizes every model.
	disk, err := gallery.ModelDiskIndex(c.o.SystemState, names...)
	if err != nil {
		return nil, fmt.Errorf("size the installed models: %w", err)
	}

	var items []reclaim.Item
	for _, name := range names {
		st := disk[name]
		if st.Err != nil {
			// A model whose files cannot be listed has an unknown size.
			// Keep it out of the plan rather than guess.
			xlog.Warn("Storage reclaim cannot size a model, it is skipped", "model", name, "error", st.Err)
			continue
		}
		size := st.Freed
		var last time.Time
		if c.o.Usage != nil {
			last = c.o.Usage.LastUsed(name)
		}
		if last.IsZero() {
			last = c.o.Now()
		}
		items = append(items, reclaim.Item{
			ID:       name,
			Size:     size,
			LastUsed: last,
			Protected: slices.Contains(loaded, name) || slices.Contains(pinned, name) ||
				(c.o.Busy != nil && c.o.Busy(name)),
		})
	}
	return items, nil
}

// Delete removes the model and forgets its usage record. A model that is
// already gone is not an error.
func (c *Collector) Delete(_ context.Context, item reclaim.Item) error {
	if _, ok := c.o.Configs.GetModelConfig(item.ID); !ok {
		if c.o.Usage != nil {
			c.o.Usage.Forget(item.ID)
		}
		return nil
	}
	err := c.o.Delete(item.ID)
	var incomplete *gallery.IncompleteDeleteError
	if errors.As(err, &incomplete) {
		// The configuration is gone, so the model is gone. Say what is left
		// and count the model as deleted.
		xlog.Warn("Storage reclaim deleted a model but could not remove all its files", "model", item.ID, "error", err)
		err = nil
	}
	if c.o.Usage != nil {
		// Also after a partial delete: the configuration goes first, so the
		// model is gone even if a later file failed.
		c.o.Usage.Forget(item.ID)
	}
	return err
}
