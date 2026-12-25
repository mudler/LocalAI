package diskreclaim_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/diskreclaim"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/reclaim/stagedcollector"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// These specs hold the boundary of the staged models tier: only a copy that a
// frontend sent to the worker, and can send again, is ever deleted. A models
// directory that is the source of the models, whatever way the worker reaches
// it, is treated as installed and is never touched.

const modelName = "m"
const modelFile = "weights.bin"

type layout struct {
	// front is the models directory of the frontend, the source.
	front string
	// worker is the models directory the worker stages into.
	worker string
}

type rig struct {
	t     *testing.T
	l     layout
	store *stagedcollector.Store
	clock time.Time
}

func newRig(t *testing.T, l layout, sharedByConfig bool) *rig {
	t.Helper()
	r := &rig{t: t, l: l, clock: time.Unix(1_000_000, 0)}
	answerer := nodes.StagedModelAnswerer{
		Replicas:     func(context.Context, string) ([]nodes.NodeModel, error) { return nil, nil },
		Config:       func(string) (config.ModelConfig, bool) { return config.ModelConfig{}, true },
		ModelsPath:   l.front,
		SharedModels: sharedByConfig,
		Staged: func(context.Context, string) (map[string][]string, error) {
			return map[string][]string{modelName: {modelFile}}, nil
		},
	}
	state := filepath.Join(t.TempDir(), "staged.json")
	s, err := stagedcollector.New(stagedcollector.Options{
		ModelsRoot: l.worker, StatePath: state, NodeID: "w1",
		Query: func(ctx context.Context, q workerctl.StagedModelsQuery) (*workerctl.StagedModelsAnswer, error) {
			return answerer.Answer(ctx, "w1", q)
		},
		Busy:     func(string) bool { return false },
		Settings: reclaim.Settings{Enabled: true},
		Now:      func() time.Time { return r.clock },
		Grace:    time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.store = s
	return r
}

// stage receives the file the way the file server of the worker does.
func (r *rig) stage() string {
	r.t.Helper()
	path := filepath.Join(r.l.worker, modelName, modelFile)
	done, err := r.store.Receive(context.Background(), modelName, path, 100, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, 100), 0o640); err != nil {
		r.t.Fatal(err)
	}
	done(true)
	r.clock = r.clock.Add(time.Hour)
	return path
}

// reclaimNow runs the disk space reclaimer with a disk that is always low.
func (r *rig) reclaimNow() diskreclaim.Report {
	r.t.Helper()
	rc := &diskreclaim.Reclaimer{
		Sources:  []diskreclaim.Source{&diskreclaim.StagedModelsSource{Collector: r.store}},
		Settings: func() diskreclaim.Settings { return diskreclaim.Settings{Enabled: true} },
		Disk: func() (diskreclaim.Disk, bool) {
			return diskreclaim.Disk{Free: 1, Low: 1 << 40}, true
		},
	}
	rep, err := rc.Run(context.Background(), diskreclaim.RunOptions{})
	if err != nil {
		r.t.Fatal(err)
	}
	return rep
}

// frontHas puts the file of the model where the frontend looks for it, so the
// frontend can send it again: the names of a staged model are relative to the
// models directory of the frontend.
func frontHas(t *testing.T, front string) string {
	t.Helper()
	mkdirs(t, front)
	p := filepath.Join(front, modelFile)
	if err := os.WriteFile(p, make([]byte, 100), 0o640); err != nil {
		t.Fatal(err)
	}
	return p
}

func exists(t *testing.T, p string) bool {
	t.Helper()
	_, err := os.Stat(p)
	return err == nil
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
}

// A copy in a directory of its own, which the frontend can send again, is the
// one case that is deleted. The source on the frontend stays.
func TestStagedCopyInASeparateDirectoryIsDeleted(t *testing.T) {
	base := t.TempDir()
	l := layout{front: filepath.Join(base, "front"), worker: filepath.Join(base, "worker")}
	mkdirs(t, l.worker)
	source := frontHas(t, l.front)
	r := newRig(t, l, false)
	staged := r.stage()
	rep := r.reclaimNow()
	if exists(t, staged) || rep.Freed == 0 {
		t.Fatalf("the staged copy must be deleted, report %+v", rep)
	}
	if !exists(t, source) {
		t.Fatal("the source of the model on the frontend must stay")
	}
}

// The worker uses the models directory of the frontend itself: a hostPath, or
// the same path on one machine. It is the source, so nothing is deleted.
func TestSameDirectoryAsTheFrontendIsNeverDeleted(t *testing.T) {
	dir := t.TempDir()
	frontHas(t, dir)
	r := newRig(t, layout{front: dir, worker: dir}, false)
	staged := r.stage()
	rep := r.reclaimNow()
	if !exists(t, staged) || rep.Freed != 0 || len(rep.Items) != 0 {
		t.Fatalf("a directory that is the source must not be touched, report %+v", rep)
	}
	if code, _ := r.store.Blocked(); code != workerctl.BlockedShared {
		t.Fatalf("the store must say the directory is shared, got %q", code)
	}
}

// A shared mount: the worker reaches the directory of the frontend under
// another path, through a link, as a network share does.
func TestSharedMountIsNeverDeleted(t *testing.T) {
	base := t.TempDir()
	front := filepath.Join(base, "share")
	mount := filepath.Join(base, "mnt-models")
	source := frontHas(t, front)
	if err := os.Symlink(front, mount); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, layout{front: front, worker: mount}, false)
	staged := r.stage()
	rep := r.reclaimNow()
	if !exists(t, staged) || !exists(t, source) || rep.Freed != 0 {
		t.Fatalf("a shared mount must not be touched, report %+v", rep)
	}
	if code, _ := r.store.Blocked(); code != workerctl.BlockedShared {
		t.Fatalf("the store must say the directory is shared, got %q", code)
	}
}

// The cluster says that every node mounts one models directory.
func TestSharedModelsModeIsNeverDeleted(t *testing.T) {
	base := t.TempDir()
	l := layout{front: filepath.Join(base, "front"), worker: filepath.Join(base, "worker")}
	mkdirs(t, l.worker)
	frontHas(t, l.front)
	r := newRig(t, l, true)
	staged := r.stage()
	if rep := r.reclaimNow(); !exists(t, staged) || rep.Freed != 0 {
		t.Fatalf("shared-models mode must delete nothing, report %+v", rep)
	}
}

// A file in the models directory of a worker that it did not receive from a
// frontend (installed on the worker, prefetched, written by a backend) is not
// in the record, so it is never a candidate, even in a directory of its own.
func TestFilesTheWorkerDidNotReceiveAreNeverCandidates(t *testing.T) {
	base := t.TempDir()
	l := layout{front: filepath.Join(base, "front"), worker: filepath.Join(base, "worker")}
	mkdirs(t, l.front, l.worker)
	own := filepath.Join(l.worker, "installed-here.gguf")
	if err := os.WriteFile(own, make([]byte, 100), 0o640); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, l, false)
	rep := r.reclaimNow()
	if !exists(t, own) || len(rep.Items) != 0 {
		t.Fatalf("a model the worker did not receive must stay, report %+v", rep)
	}
}

// A copy that the frontend no longer has cannot be fetched again, so it stays.
func TestCopyTheFrontendCannotSendAgainStays(t *testing.T) {
	base := t.TempDir()
	l := layout{front: filepath.Join(base, "front"), worker: filepath.Join(base, "worker")}
	mkdirs(t, l.front, l.worker)
	r := newRig(t, l, false) // the frontend has no copy of the file
	staged := r.stage()
	if rep := r.reclaimNow(); !exists(t, staged) || rep.Freed != 0 {
		t.Fatalf("a copy that cannot be fetched again must stay, report %+v", rep)
	}
}
