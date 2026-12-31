// SPDX-License-Identifier: MIT

package localaitools

import (
	"errors"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Replication admission", func() {
	It("protects in-process state changes and inference without stopping recovery tools", func() {
		f := &fakeClient{}
		err := errors.New("replication overdue")
		var paused atomic.Bool
		paused.Store(true)
		ctx, session, closeSession := connectInMemory(f, Options{AdmitMutation: func() error {
			if paused.Load() {
				return err
			}
			return nil
		}})
		DeferCleanup(closeSession)
		for name, action := range map[string]string{
			ToolInstallModel: "", ToolDeleteModel: "", ToolRerank: "", ToolProjects: "delete", ToolPlugins: PluginsActionEnable, ToolVoiceProfile: ActionDelete,
		} {
			r := callTool(ctx, session, name, map[string]string{"action": action})
			Expect(r.IsError).To(BeTrue(), name)
			Expect(resultText(r)).To(ContainSubstring(err.Error()), name)
		}
		Expect(f.recorded()).To(BeEmpty())
		Expect(callTool(ctx, session, ToolReplicationStatus, map[string]string{}).IsError).To(BeFalse())
		Expect(callTool(ctx, session, ToolRunReplication, map[string]string{"action": "verify"}).IsError).To(BeFalse())
		Expect(f.recorded()).To(HaveLen(2))
		for name, action := range map[string]string{
			ToolVoiceProfile: ActionList, ToolProjects: ActionList, ToolPlugins: PluginsActionBrowse, ToolListModels: "",
		} {
			Expect(needsAdmission(name, action)).To(BeFalse(), name)
		}
		paused.Store(false)
		Expect(callTool(ctx, session, ToolReloadModels, map[string]string{}).IsError).To(BeFalse())
		Expect(f.recorded()).To(HaveLen(3))
	})
})
