package application

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/loadoutcome"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
)

// recordLoadOutcomes starts the record of how the last load of each model
// ended. The model loader reports the loads of this machine, the router those
// on the workers; both report on the frontend that ran the load, and the
// record is shared with the other frontends.
func (a *Application) recordLoadOutcomes(ctx context.Context) error {
	var (
		bus    messaging.Broadcaster
		router *nodes.SmartRouter
	)
	switch {
	case a.distributed != nil:
		bus, router = a.distributed.Broadcaster, a.distributed.Router
	case a.Workers() != nil:
		router = a.Workers().Router
	}
	outcomes, err := loadoutcome.New(ctx, bus)
	if err != nil {
		return err
	}
	a.loadOutcomes = outcomes
	a.modelLoader.SetLoadObserver(func(ev model.BackendLoadEvent) {
		outcomes.Record(loadoutcome.Outcome{
			Model:     ev.ModelID,
			Backend:   ev.Backend,
			StartedAt: time.Now().Add(-ev.Duration),
		}, ev.Err)
	})
	hookLoadOutcomes(outcomes, router)
	return nil
}

// hookLoadOutcomes records the loads that the router sends to the workers. The
// router of a worker pool that is built late gets it when it is built.
func hookLoadOutcomes(outcomes *loadoutcome.Service, router *nodes.SmartRouter) {
	if outcomes == nil || router == nil {
		return
	}
	router.SetLoadOutcomeHook(func(ev nodes.LoadOutcomeEvent) {
		outcomes.Record(loadoutcome.Outcome{
			Model:     ev.Model,
			NodeID:    ev.NodeID,
			NodeName:  ev.NodeName,
			Replica:   ev.Replica,
			Backend:   ev.Backend,
			StartedAt: ev.StartedAt,
		}, ev.Err)
	})
}

// LoadOutcomes returns the record of how the last load of each model ended.
func (a *Application) LoadOutcomes() *loadoutcome.Service {
	return a.loadOutcomes
}
