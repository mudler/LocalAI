// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/addons/sandbox/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type slowPreparation struct {
	fakeSettings
	started chan context.Context
	release chan struct{}
	calls   atomic.Int32
}

func (s *slowPreparation) PrepareProfile(ctx context.Context, profile string) {
	s.calls.Add(1)
	s.started <- ctx
	<-s.release
}

func TestAcceptedSelectionSchedulesWithoutRunningACommand(t *testing.T) {
	p := &slowPreparation{started: make(chan context.Context, 2), release: make(chan struct{})}
	defer close(p.release)
	run := &fakeRunner{}
	rt := tools.New(run, p, nil)
	act := rt.(contract.ActRuntime)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := env(contract.PrepareProfileTool, "alice", "chat1", map[string]any{"profile": "media"})
	if _, err := rt.Read(ctx, e); err == nil {
		t.Fatal("a read must never prepare an image")
	}
	for _, id := range []string{"unknown", "registry:tag", ""} {
		if _, err := act.Act(ctx, env(contract.PrepareProfileTool, "alice", "chat1", map[string]any{"profile": id})); err == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	returned := make(chan error, 1)
	go func() { _, err := act.Act(ctx, e); returned <- err }()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("selection waited for the image")
	}
	var worker context.Context
	select {
	case worker = <-p.started:
	case <-time.After(time.Second):
		t.Fatal("no preparation")
	}
	cancel()
	if worker.Err() != nil {
		t.Fatal("preparation tied to request")
	}
	if _, err := act.Act(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if p.calls.Load() != 1 || len(run.got) != 0 {
		t.Fatal("repeated preparation or command execution")
	}
}

type queuedPreparation struct {
	fakeProfileSettings
	release chan struct{}
}

func (s *queuedPreparation) PrepareProfile(ctx context.Context, id string) { <-s.release }

func TestStatusSeesPreparationBeforeWorkerPulls(t *testing.T) {
	p := &queuedPreparation{release: make(chan struct{})}
	defer close(p.release)
	p.states = []profiles.State{{ID: "media", Phase: profiles.PhaseIdle}, {ID: "base", Phase: profiles.PhaseIdle}}
	rt := tools.New(nil, p, nil)
	e := env(contract.PrepareProfileTool, "alice", "chat1", map[string]any{"profile": "media"})
	if _, err := rt.(contract.ActRuntime).Act(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	// The worker is gated before touching the cache. Status must expose the
	// accepted work immediately, even though Delivery still reports idle.
	e = env(tools.ToolStatus, "alice", "", map[string]any{})
	res, err := rt.Read(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Profiles []profiles.State }
	if err = json.Unmarshal(res.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Profiles) != 2 || got.Profiles[0].Phase != profiles.PhasePulling || got.Profiles[1].Phase != profiles.PhaseIdle || p.states[0].Phase != profiles.PhaseIdle {
		t.Fatalf("unexpected preparation status: %+v", got.Profiles)
	}
}
