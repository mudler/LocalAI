// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/benbjohnson/litestream"
	"github.com/benbjohnson/litestream/file"
)

// On Unix, closing a raw descriptor for an SQLite file can release the locks
// of every connection in the process. Litestream needs such a descriptor.
// One child of the running binary owns all WAL readers. It gets only local
// paths over private pipes, never the receiver URL or token.
const walWorkerArg = "--internal-replication-wal"

// Compact batches of changes separately from the base. Rewriting the base
// every time a busy database reaches maxSegments defeats incremental upload.
const compactBatch = 32

type walRequest struct {
	Source string
	Root   string
}

type walResponse struct {
	Parts    []walPart
	Size     int64
	Rollback bool
	Failed   bool
}

type walPart struct {
	Path     string
	Min, Max uint64
}

// RunWALWorker handles the private child invocation before starting the
// application or opening its databases. EOF also stops an orphaned reader.
func RunWALWorker() bool {
	if len(os.Args) != 2 || os.Args[1] != walWorkerArg {
		return false
	}
	requests := make(chan walRequest)
	go func() {
		defer close(requests)
		in := json.NewDecoder(os.Stdin)
		for {
			var req walRequest
			if in.Decode(&req) != nil {
				return
			}
			requests <- req
		}
	}()
	out := json.NewEncoder(os.Stdout)
	readers := make(map[string]*walReader)
	defer func() {
		// The parent normally removes its spool. Clean up our own streams
		// on EOF as well, in case the parent exited unexpectedly.
		for _, reader := range readers {
			reader.close()
			if reader.dir != "" {
				_ = os.RemoveAll(reader.dir)
			}
		}
	}()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case now := <-tick.C:
			for _, reader := range readers {
				if reader.db != nil && now.Sub(reader.used) > 15*time.Second && reader.stale() {
					reader.close()
				}
			}
		case req, ok := <-requests:
			if !ok {
				return true
			}
			reader := readers[req.Source]
			if reader == nil {
				reader = &walReader{}
				readers[req.Source] = reader
			}
			reply, err := reader.capture(req)
			if err != nil {
				reader.close()
				reply = walResponse{Failed: true}
			}
			if out.Encode(reply) != nil {
				return true
			}
		}
	}
}

type walReader struct {
	db        *litestream.DB
	client    *file.ReplicaClient
	info      os.FileInfo
	dir       string
	used      time.Time
	rotate    bool
	compacted uint64
}

// Leave quiet databases ready for the next delta. A slow peer must not
// keep an unbounded backlog, or a replaced database open, indefinitely.
func (r *walReader) stale() bool {
	info, err := os.Lstat(r.db.Path())
	if err != nil || !os.SameFile(info, r.info) {
		return true
	}
	stats, err := r.db.LocalLTXStats()
	return err != nil || stats.TotalFiles >= maxSegments || stats.TotalBytes > max(64<<20, 2*info.Size())
}

func (r *walReader) close() {
	if r.db != nil {
		// Only the previous acknowledged plan matters. A final sync here
		// would create data that the parent can no longer publish.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = r.db.Close(ctx)
		r.db = nil
	}
}

func (r *walReader) capture(req walRequest) (walResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	var result walResponse
	info, err := os.Lstat(req.Source)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(req.Source) {
		return result, ErrInvalid
	}
	fresh := r.db == nil || r.rotate || !os.SameFile(info, r.info)
	if fresh {
		r.close()
		if r.dir != "" {
			if err := os.RemoveAll(r.dir); err != nil {
				return result, err
			}
		}
		// Litestream's Open sets journal_mode=WAL. Never change the user's
		// rollback-journal setting (e.g. for a network-mounted database).
		wal, err := usesWAL(ctx, req.Source)
		if err != nil || !wal {
			return walResponse{Rollback: !wal}, err
		}
		r.dir, err = os.MkdirTemp(req.Root, "stream-*")
		if err != nil {
			return result, err
		}
		r.info = info
		r.rotate = false
		r.client = file.NewReplicaClient(filepath.Join(r.dir, "ready"))
		r.db = litestream.NewDB(req.Source)
		r.db.SetMetaPath(filepath.Join(r.dir, "meta"))
		// Only the current plan is needed locally. The receiver owns
		// retention of older points, including their individual deltas.
		r.db.L0Retention = time.Nanosecond
		r.db.VerifyCompaction = true
		r.db.Replica = litestream.NewReplicaWithClient(r.db, r.client)
		r.db.SetLogger(slog.New(slog.DiscardHandler))
		// Keep the WAL monitor checkpointing even during a slow upload.
		// The ready directory only changes when the parent requests a plan.
		r.db.Replica.MonitorEnabled = false
		if err := r.db.Open(); err != nil {
			return result, err
		}
	}
	r.used = time.Now()
	if err := r.db.SyncAndWait(ctx); err != nil {
		return result, err
	}
	target := r.db.Replica.Pos().TXID
	if fresh {
		// The first sync writes a standalone snapshot at SnapshotLevel.
		r.compacted = uint64(target)
	} else if uint64(target) >= r.compacted+compactBatch {
		info, err := r.db.Compact(ctx, 1)
		if err != nil {
			return result, err
		}
		r.compacted = uint64(info.MaxTXID)
	}
	plan, err := litestream.CalcRestorePlan(ctx, r.client, target, time.Time{}, r.db.Logger)
	if err != nil || len(plan) == 0 || plan[len(plan)-1].MaxTXID != target {
		return result, ErrCorrupt
	}
	// A backlog can exceed the restore bound between requests. Re-seed
	// from the current committed database without dropping a remote point.
	if len(plan) > maxSegments {
		if fresh {
			return result, ErrInvalid
		}
		r.rotate = true
		return r.capture(req)
	}
	var deltaBytes int64
	for i, part := range plan {
		result.Parts = append(result.Parts, walPart{
			Path: r.client.LTXFilePath(part.Level, part.MinTXID, part.MaxTXID),
			Min:  uint64(part.MinTXID), Max: uint64(part.MaxTXID),
		})
		if i > 0 {
			deltaBytes += part.Size
		}
	}
	last := plan[len(plan)-1]
	h, err := litestream.FetchLTXHeader(ctx, r.client, last)
	if err != nil {
		return result, err
	}
	result.Size = int64(h.Commit) * int64(h.PageSize)
	r.rotate = len(plan) == maxSegments || deltaBytes > max(32<<20, plan[0].Size)
	return result, nil
}

func usesWAL(ctx context.Context, src string) (bool, error) {
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(src))
	if err != nil {
		return false, err
	}
	defer func() { _ = db.Close() }()
	var mode string
	err = db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode)
	return strings.EqualFold(mode, "wal"), err
}
