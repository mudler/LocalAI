// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("agent runs on an instance that accepts workers", func() {
	It("keeps chats and agent jobs in this process while a worker is connected", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		state, err := system.GetSystemState(system.WithModelPath(GinkgoT().TempDir()), system.WithBackendPath(GinkgoT().TempDir()))
		Expect(err).NotTo(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(state), config.DisableMetricsEndpoint,
			config.WithDisableStats(true), config.WithDataPath(filepath.Join(GinkgoT().TempDir(), "data")),
			config.WithAcceptWorkers)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(app.Shutdown()).To(Succeed()) })

		// A worker of each kind is connected.
		pool := app.Workers()
		Expect(pool).NotTo(BeNil(), "the pool is on")
		for _, n := range []*nodes.BackendNode{
			{Name: "gpu-worker", NodeType: nodes.NodeTypeBackend},
			{Name: "agent-worker", NodeType: nodes.NodeTypeAgent},
		} {
			Expect(pool.Registry.Register(ctx, n, true)).To(Succeed())
		}

		Expect(app.Distributed()).To(BeNil(), "a worker pool is not distributed mode")
		Expect(app.studioChatWorkers()).To(BeNil(), "no run is handed to a worker process")
		Expect(app.StudioService()).NotTo(BeNil())
		Expect(app.StudioJobs()).NotTo(BeNil(), "the agent job host runs in this process")
	})
})
