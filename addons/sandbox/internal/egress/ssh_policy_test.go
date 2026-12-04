//go:build linux

// SPDX-License-Identifier: MIT
package egress_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/egress"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostsettings"
	policy "github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/egresspolicy"
)

// Stand in for the host-operation transport, not its decision. The owner
// gateway handles writes; every connection reads its current durable policy.
// The caller identity is supplied on the host side, never by the guest.
type gitOwner struct {
	gateway *gateway.Gateway
	admin   contract.Actor
	chat    atomic.Value // policy.Chat
	caller  atomic.Value // authenticated add-on ID
	last    atomic.Value // observed policy.Verdict, never supplied by the test
	seq     int
}

func newGitOwner(httpsPort int) *gitOwner {
	legacy := hostsettings.Policy{Ceiling: "all", Default: "all", Ports: strconv.Itoa(httpsPort), AllowedHosts: "git.test,alias.test,https.example.com"}
	store, err := hostsettings.Open(filepath.Join(GinkgoT().TempDir(), "owner.json"), hostsettings.StandaloneBootstrap(legacy, false))
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(store.Close)
	g := &gitOwner{admin: contract.Actor{Mode: "local-owner"}}
	g.gateway = &gateway.Gateway{HostSettings: store, Revalidate: func(context.Context, contract.Actor) error { return nil }, HostSettingsAdmin: func(_ context.Context, a contract.Actor) error {
		if a != g.admin {
			return gateway.ErrForbidden
		}
		return nil
	}}
	g.chat.Store(policy.Chat{Preset: policy.PresetAll})
	g.caller.Store(policy.SandboxAddonID)
	return g
}

func (g *gitOwner) update(actor contract.Actor, patch hostsettings.Patch) error {
	ctx := context.Background()
	snapshot, err := g.gateway.HostSettingsInternalSnapshot(ctx)
	if err != nil {
		return err
	}
	g.seq++
	_, err = g.gateway.UpdateHostSettings(ctx, actor, patch, snapshot.Revision, fmt.Sprintf("git-fixture-%d", g.seq))
	return err
}

func (g *gitOwner) Check(ctx context.Context, _ string, a egress.CheckArgs) (egress.Verdict, error) {
	snap, err := g.gateway.HostSettingsInternalSnapshot(ctx)
	if err != nil {
		return egress.Verdict{}, err
	}
	p := snap.Policy
	destinations, err := egresspolicy.ParseAllowedDestinations(p.AllowedDestinations)
	if err != nil {
		return egress.Verdict{}, err
	}
	hosts, err := egresspolicy.ParseEgressAllowedHosts(p.AllowedHosts, p.AllowPrivate)
	if err != nil {
		return egress.Verdict{}, err
	}
	ports, err := egresspolicy.ParseEgressPorts(p.Ports)
	if err != nil {
		return egress.Verdict{}, err
	}
	settings := policy.Settings{Ceiling: policy.Preset(p.Ceiling), Default: policy.Preset(p.Default), Ports: ports, AllowPrivate: p.AllowPrivate, AllowedHosts: hosts, AllowedDestinations: destinations}
	req := policy.Request{AddonID: g.caller.Load().(string), Host: a.Host, Port: a.Port, Kind: a.Kind, TLS: a.TLS, Private: a.Private}
	v := policy.Decide(settings, g.chat.Load().(policy.Chat), req, policy.BuiltinRegistries())
	g.last.Store(v)
	return egress.Verdict{Action: v.Action, Reason: v.Reason, AllowPrivate: v.AllowPrivate}, nil
}

func (g *gitOwner) Audit(context.Context, string, []egress.Event) error { return nil }
