package application

import (
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/routing/pii"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("PII detector that is a failover chain", func() {
	// detector builds a pattern detector; policy is the rest of its
	// pii_detection block.
	detector := func(policy string) string {
		return "pii_detection:\n  patterns:\n    - name: KEY\n      match: sk-[a-z]+\n" + policy
	}
	resolve := func(first, second, ownBlock string) pii.NERConfig {
		dir := GinkgoT().TempDir()
		configs := map[string]string{
			"first": first, "second": second,
			"chain": ownBlock + "failover:\n  targets:\n    - model: first\n    - model: second\n",
		}
		for name, body := range configs {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte("name: "+name+"\n"+body), 0o600)).To(Succeed())
		}
		state, err := system.GetSystemState(system.WithModelPath(dir))
		Expect(err).ToNot(HaveOccurred())
		app := newApplication(config.NewApplicationConfig(config.WithSystemState(state), config.WithDataPath(dir)))
		Expect(app.ModelConfigLoader().LoadModelConfigsFromPath(dir)).To(Succeed())
		app.failoverManager = failover.New(app.ModelConfigLoader())
		app.failoverManager.Sync()
		nc, ok := app.PIINERResolver()("chain")
		Expect(ok).To(BeTrue())
		return nc
	}
	action := func(nc pii.NERConfig, group string) pii.Action {
		a, ok := nc.ResolveAction(group)
		Expect(ok).To(BeTrue())
		return a
	}

	It("applies the strictest policy of the targets, whichever answers", func() {
		nc := resolve(
			detector("  default_action: allow\n"),
			detector("  default_action: mask\n  entity_actions:\n    KEY: block\n"),
			"")
		Expect(action(nc, "KEY")).To(Equal(pii.ActionBlock))
		Expect(action(nc, "OTHER")).To(Equal(pii.ActionMask))
	})

	It("never weakens a target with a partial block of its own", func() {
		block := detector("  default_action: block\n")
		nc := resolve(block, block, "pii_detection:\n  entity_actions:\n    KEY: mask\n")
		Expect(action(nc, "KEY")).To(Equal(pii.ActionBlock))
		Expect(action(nc, "OTHER")).To(Equal(pii.ActionBlock))
	})

	It("lets the chain's own block tighten the targets", func() {
		mask := detector("")
		nc := resolve(mask, mask, "pii_detection:\n  entity_actions:\n    KEY: block\n")
		Expect(action(nc, "KEY")).To(Equal(pii.ActionBlock))
		Expect(action(nc, "OTHER")).To(Equal(pii.ActionMask))
	})
})
