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
// because the tools of a turn write the jobs. Only a frontend that runs
// background work drives them, and in a cluster one at a time: the one that
// holds the advisory lock.
func (a *Application) startStudioHandover(svc *studio.Service) {
	st := a.studioHandoverStore
	if st == nil || a.studioConnStore == nil {
		return
	}
	drives := !a.applicationConfig.Distributed.ChatWorker && !a.ownsAddonsOnly()
	opts := studio.HandoverOptions{Store: st, Bindings: a.studioConnStore}
	if drives && a.Distributed() != nil && a.authDB != nil {
		opts.Lead = a.studioLeader(advisorylock.KeyChatsHandover, "Handovers")
	}
	host, err := studio.NewHandovers(svc, opts)
	if err != nil {
		xlog.Warn("Handovers disabled: failed to start", "error", err)
		return
	}
	svc.SetHandovers(host)
	a.studioHandovers = host
	if drives {
		ctx, cancel := context.WithCancel(a.backgroundContext())
		a.studioHandoversStop = cancel
		go host.Run(ctx)
	}
}
