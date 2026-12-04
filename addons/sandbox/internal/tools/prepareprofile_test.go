// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/profiles"
	"github.com/mudler/LocalAI/addons/sandbox/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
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
	e := env(tools.ToolPrepareProfile, "alice", "chat1", map[string]any{"key": "media"})
	if _, err := rt.Read(ctx, e); err == nil {
		t.Fatal("a read must never prepare an image")
	}
	for _, id := range []string{"unknown", "registry:tag", ""} {
		if _, err := act.Act(ctx, env(tools.ToolPrepareProfile, "alice", "chat1", map[string]any{"key": id})); err == nil {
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
	e := env(tools.ToolPrepareProfile, "alice", "chat1", map[string]any{"key": "media"})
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

type customPreparation struct {
	fakeSettings
	sets             chan contract.CustomProfiles
	declared, custom chan string
	syncCtx          context.Context
}

func newCustomPreparation() *customPreparation {
	return &customPreparation{sets: make(chan contract.CustomProfiles, 8), declared: make(chan string, 8), custom: make(chan string, 8)}
}

func (s *customPreparation) SyncCustom(ctx context.Context, set contract.CustomProfiles) {
	s.syncCtx = ctx
	s.sets <- set
}
func (s *customPreparation) PrepareCustom(_ context.Context, id string)  { s.custom <- id }
func (s *customPreparation) PrepareProfile(_ context.Context, id string) { s.declared <- id }

const customImage = "reg.example/tools@sha256:0000000000000000000000000000000000000000000000000000000000000000"

func customSet(id, image string) map[string]any {
	return map[string]any{"custom": map[string]any{
		"selected": map[string]any{"id": id, "title": "Tools", "image": image, "tools": []string{"bash"}},
		"live":     []string{id},
	}}
}

func prepare(p tools.Settings, args map[string]any) error {
	rt := tools.New(&fakeRunner{}, p, nil).(contract.ActRuntime)
	_, err := rt.Act(context.Background(), env(tools.ToolPrepareProfile, "alice", "chat1", args))
	return err
}

func TestPrepareOfACustomKeySchedulesItsDefinition(t *testing.T) {
	g := NewWithT(t)
	p := newCustomPreparation()
	g.Expect(prepare(p, map[string]any{"key": "tools", "execution": customSet("tools", customImage)})).To(Succeed())
	var set contract.CustomProfiles
	// Taken in before the action returns: a late worker must not bring back
	// the set of an earlier request.
	g.Expect(p.sets).To(Receive(&set))
	g.Expect(p.syncCtx.Done()).To(BeNil(), "not tied to the request")
	g.Eventually(p.custom).Should(Receive(Equal("tools")))
	g.Expect(set.Selected).NotTo(BeNil())
	g.Expect(set.Selected.Image).To(Equal(customImage))
	g.Expect(set.Live).To(Equal([]string{"tools"}))
	g.Consistently(p.declared, 50*time.Millisecond).ShouldNot(Receive())
}

func TestPrepareOfADeclaredKeySyncsTheCustomSet(t *testing.T) {
	g := NewWithT(t)
	p := newCustomPreparation()
	g.Expect(prepare(p, map[string]any{"key": "media", "execution": customSet("tools", customImage)})).To(Succeed())
	var set contract.CustomProfiles
	g.Expect(p.sets).To(Receive(&set))
	g.Expect(set.Live).To(Equal([]string{"tools"}))
	g.Expect(set.Selected).To(BeNil(), "only the key of the call is prepared")
	g.Eventually(p.declared).Should(Receive(Equal("media")))
	g.Consistently(p.custom, 50*time.Millisecond).ShouldNot(Receive())
}

func TestPrepareRefusesWhatTheHostWouldNotSend(t *testing.T) {
	g := NewWithT(t)
	p := newCustomPreparation()
	good := customSet("tools", customImage)
	six := map[string]any{"custom": map[string]any{"live": []string{"a", "b", "c", "d", "e", "f"}}}
	for name, args := range map[string]map[string]any{
		"custom key without execution":   {"key": "tools"},
		"execution without custom":       {"key": "tools", "execution": map[string]any{}},
		"null execution":                 {"key": "media", "execution": nil},
		"another selected ID":            {"key": "other", "execution": good},
		"no selected":                    {"key": "tools", "execution": map[string]any{"custom": map[string]any{"live": []string{"tools"}}}},
		"empty image":                    {"key": "tools", "execution": customSet("tools", "")},
		"tag":                            {"key": "tools", "execution": customSet("tools", "reg.example/tools:latest")},
		"local layout":                   {"key": "tools", "execution": customSet("tools", "oci-layout:"+customImage)},
		"overlay":                        {"key": "tools", "execution": customSet("tools", "overlay:"+customImage)},
		"declared key with a bad image":  {"key": "media", "execution": customSet("tools", "reg.example/tools:latest")},
		"too many profiles":              {"key": "media", "execution": six},
		"third unknown argument":         {"key": "media", "image": customImage},
		"unknown argument and execution": {"key": "tools", "execution": good, "image": customImage},
	} {
		g.Expect(prepare(p, args)).To(MatchError(protocol.ErrBadRequest), name)
	}
	g.Consistently(p.sets, 50*time.Millisecond).ShouldNot(Receive())
	g.Expect(p.declared).NotTo(Receive())
}

func TestNeitherReadPreparesACustomProfile(t *testing.T) {
	g := NewWithT(t)
	p := newCustomPreparation()
	rt := tools.New(&fakeRunner{}, p, nil)
	args := func() map[string]any {
		return map[string]any{"key": "tools", "execution": customSet("tools", customImage)}
	}
	_, err := rt.Read(context.Background(), env(tools.ToolPrepareProfile, "alice", "chat1", args()))
	g.Expect(err).To(HaveOccurred())
	_, err = rt.Read(context.Background(), env(tools.ToolStatus, "alice", "", args()))
	g.Expect(err).NotTo(HaveOccurred())
	g.Consistently(p.sets, 50*time.Millisecond).ShouldNot(Receive())
	g.Expect(p.declared).NotTo(Receive())
}
