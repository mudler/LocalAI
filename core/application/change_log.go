package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
)

// changeLogDBFile keeps the change log of a server without a user database,
// below the data path.
const changeLogDBFile = "change_log.db"

// startChangeLog opens the change log and gives it to the gallery service,
// before the first operation of the start. Distributed mode: shared state, the
// rows in the shared database; every frontend writes the changes it runs and
// one that stops leaves them to the others (GalleryService.RunChangeLog).
//
// Without a store the finished operations are kept in memory, as they were
// before the change log.
func (a *Application) startChangeLog() {
	gs := a.GalleryService()
	if gs == nil {
		return
	}
	keep := upgradeRunRetention(a.applicationConfig.UpgradeRunKeep, a.applicationConfig.UpgradeRunRetentionDays)
	var store *distributed.ChangeLogStore
	closeDB := func() {}
	if d := a.distributed; d != nil && d.DistStores != nil && d.DistStores.Changes != nil {
		store = d.DistStores.Changes
		if d.DistStores.Gallery != nil {
			if err := galleryop.ImportGalleryOperations(d.DistStores.Gallery, store, keep.MaxAge); err != nil {
				xlog.Warn("Could not copy the earlier operations into the change log", "error", err)
			}
		}
	} else {
		db := a.authDB
		if db == nil {
			if a.applicationConfig.DataPath == "" {
				xlog.Warn("The change log is not available: no database and no data path to keep it in")
				return
			}
			var err error
			if db, err = auth.OpenSQLiteFile(filepath.Join(a.applicationConfig.DataPath, changeLogDBFile)); err != nil {
				xlog.Warn("The change log is not available", "error", err)
				return
			}
			closeDB = func() {
				if sqlDB, err := db.DB(); err == nil {
					_ = sqlDB.Close()
				}
			}
		}
		var err error
		if store, err = distributed.NewChangeLogStore(db); err != nil {
			closeDB()
			xlog.Warn("The change log is not available", "error", err)
			return
		}
	}
	gs.SetChangeLog(store)
	ctx, stop := context.WithCancel(a.applicationConfig.Context)
	done := make(chan struct{})
	alone := a.distributed == nil
	if alone {
		// Here and not in the loop: it must end before the first operation of
		// this start is written.
		if _, err := store.Interrupt(0); err != nil {
			xlog.Warn("Could not close the interrupted changes", "error", err)
		}
	}
	go func() {
		defer close(done)
		gs.RunChangeLog(ctx, keep.MaxAge, keep.Keep)
	}()
	a.changeLogStop = func() {
		stop()
		<-done
		gs.SetChangeLog(nil)
		closeDB()
	}
}

// stopChangeLog ends the upkeep and closes the store. What still runs is
// closed as interrupted by the next start, or by another frontend.
func (a *Application) stopChangeLog() {
	if a.changeLogStop != nil {
		a.changeLogStop()
		a.changeLogStop = nil
	}
}
