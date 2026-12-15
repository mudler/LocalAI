package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/handover"
)

// initStudioHandoverStore opens the store of the handover jobs of the chats,
// beside the chats: GORM on the auth database, JSON files under the data path,
// or memory.
func (a *Application) initStudioHandoverStore() error {
	var (
		st  handover.Store
		err error
	)
	switch {
	case a.authDB != nil:
		st, err = handover.NewGORM(a.authDB)
	case a.applicationConfig.DataPath != "":
		st, err = handover.NewJSON(filepath.Join(a.applicationConfig.DataPath, "chats", "handovers"))
	default:
		st, err = handover.NewJSON("")
	}
	if err != nil {
		return err
	}
	a.studioHandoverStore = st
	return nil
}

// startStudioHandover gives every process that runs turns the handover host,
// because the tools of a turn write the jobs.
func (a *Application) startStudioHandover(svc *studio.Service) {
	st := a.studioHandoverStore
	if st == nil || a.studioConnStore == nil {
		return
	}
	opts := studio.HandoverOptions{Store: st, Bindings: a.studioConnStore}
	if a.drivesHandovers() && a.Distributed() != nil && a.authDB != nil {
		opts.Lead = a.studioLeader(advisorylock.KeyChatsHandover, "Handovers")
	}
	host, err := studio.NewHandovers(svc, opts)
	if err != nil {
		xlog.Warn("Handovers disabled: failed to start", "error", err)
		return
	}
	svc.SetHandovers(host)
	a.studioHandovers = host
}

// drivesHandovers says whether this process runs the background work that
// drives the jobs. In a cluster one such frontend does at a time: the one that
// holds the advisory lock.
func (a *Application) drivesHandovers() bool {
	return !a.applicationConfig.Distributed.ChatWorker && !a.ownsAddonsOnly()
}

// driveStudioHandover starts the passes over the jobs. It comes after the
// connectors and the loops: a pass reads the rights of a worker from the first
// and whether a worker still waits from the second.
func (a *Application) driveStudioHandover() {
	if a.studioHandovers == nil || !a.drivesHandovers() {
		return
	}
	ctx, cancel := context.WithCancel(a.backgroundContext())
	a.studioHandoversStop = cancel
	go a.studioHandovers.Run(ctx)
}
