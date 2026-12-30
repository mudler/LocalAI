// SPDX-License-Identifier: MIT

package application

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/replication"
	"github.com/mudler/LocalAI/core/services/upgraderun"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Replication admission", func() {
	It("holds automatic upgrades until the primary has loaded its write policy", func() {
		a := &Application{applicationConfig: &config.ApplicationConfig{WaitForReplication: true}}
		Expect(a.AdmitMutation()).To(MatchError(replication.ErrBlocked))
		owner := &fakeAddonOwner{}
		a.autoUpgradeAddonsWith(context.Background(), owner)
		Expect(owner.inline).To(BeZero())
		svc := &fakeRunService{}
		r := runnerOf(svc, time.Millisecond)
		defer r.Close()
		r.admit = a.AdmitMutation
		items := []upgraderun.StartItem{{Name: "test"}}
		Expect(r.begin(context.Background(), "backends", items)).To(Equal(autoRunRefused))
		Expect(svc.count()).To(BeZero())
		a.applicationConfig.WaitForReplication = false
		Expect(a.AdmitMutation()).To(Succeed())
		Expect(r.begin(context.Background(), "backends", items)).To(Equal(autoRunStarted))
		Expect(svc.count()).To(Equal(1))
	})
})
