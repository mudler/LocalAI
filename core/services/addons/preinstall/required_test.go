// SPDX-License-Identifier: MIT
package preinstall_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/preinstall"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a required add-on", func() {
	var r *rig
	BeforeEach(func() { r = newRig() })

	// required is a preinstall file that marks its one entry required.
	required := func(path, who string) config.AddonPreinstall {
		p := r.file(path, who)
		p.Addons[0].Required = true
		return p
	}
	// boot restarts the owner with the file and applies it, as a start does.
	boot := func(p config.AddonPreinstall) []preinstall.Failure {
		GinkgoHelper()
		r.deployment = p
		r.restart()
		return preinstall.Apply(ctx, r.manager, p)
	}
	submit := func(op, action string) (addons.OperationStatus, error) {
		return r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: op, AddonID: addonID, Action: action})
	}
	refused := func(op, action string) {
		GinkgoHelper()
		before := r.status()
		st, err := submit(op, action)
		var cause *addons.FailureCause
		Expect(err).To(MatchError(addons.ErrOperationFailed))
		Expect(errors.As(err, &cause)).To(BeTrue())
		Expect(cause.Code).To(Equal("required_by_deployment"))
		Expect(gateway.IsOperationCause(cause.Code)).To(BeTrue())
		Expect(st.FailureCode).To(Equal("required_by_deployment"))
		after := r.status()
		Expect(after.Installed).To(Equal(before.Installed))
		Expect(after.DesiredEnabled).To(Equal(before.DesiredEnabled))
		// Nothing is recorded, so nothing can be resumed later.
		_, err = r.manager.OperationStatus(ctx, admin, op)
		Expect(err).To(MatchError(addons.ErrOperationNotFound))
	}
	view := func() (bool, bool) {
		GinkgoHelper()
		list, err := r.manager.Apps(ctx, admin)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		installed, err := r.manager.Installed(ctx, admin)
		Expect(err).NotTo(HaveOccurred())
		Expect(installed).To(HaveLen(1))
		Expect(installed[0].Required).To(Equal(list[0].Admin.Required))
		return list[0].Admin.Required, list[0].Admin.CanStop
	}

	It("cannot be disabled (the stop route) or uninstalled, also after a restart", func() {
		p := required(r.bundleFile(seed{version: "1.2.3"}), "")
		Expect(boot(p)).To(BeEmpty())
		refused("off", "disable")
		refused("rm", "uninstall")
		Expect(boot(p)).To(BeEmpty())
		refused("off-2", "disable")
		req, stop := view()
		Expect(req).To(BeTrue())
		Expect(stop).To(BeFalse())
		st := r.status()
		Expect(st.Installed).To(BeTrue())
		Expect(st.DesiredEnabled).To(BeTrue())
	})

	It("keeps its data: a purge is refused", func() {
		p := required(r.bundleFile(seed{version: "1.2.3"}), "")
		Expect(boot(p)).To(BeEmpty())
		r.keepData()
		_, err := r.recovery.Purge(ctx, admin, addonID, recovery.PurgeScope{Data: true, Backups: true, RecoveryCopies: true}, addonID)
		Expect(err).To(MatchError(recovery.ErrRequired))
		Expect(filepath.Join(r.dir, "owner", "data", addonID, "kept")).To(BeARegularFile())
	})

	It("leaves an add-on the file does not mark as it was", func() {
		p := r.file(r.bundleFile(seed{version: "1.2.3"}), "")
		Expect(boot(p)).To(BeEmpty())
		req, stop := view()
		Expect(req).To(BeFalse())
		Expect(stop).To(BeTrue())
		_, err := submit("off", "disable")
		Expect(err).NotTo(HaveOccurred())
		_, err = submit("rm", "uninstall")
		Expect(err).NotTo(HaveOccurred())
	})

	It("lasts only while the file lists the entry", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		Expect(boot(required(path, ""))).To(BeEmpty())
		refused("off", "disable")
		Expect(boot(config.AddonPreinstall{})).To(BeEmpty())
		req, _ := view()
		Expect(req).To(BeFalse())
		_, err := submit("rm", "uninstall")
		Expect(err).NotTo(HaveOccurred())
	})

	It("can be turned on when it was off before the file required it", func() {
		path := r.bundleFile(seed{version: "1.2.3"})
		Expect(boot(r.file(path, ""))).To(BeEmpty())
		r.command("off", "disable")
		Expect(boot(required(path, ""))).To(BeEmpty())
		_, err := submit("on", "enable")
		Expect(err).NotTo(HaveOccurred())
		refused("off-2", "disable")
	})

	It("is still upgraded by a newer bundle, with data too", func() {
		Expect(boot(required(r.bundleFile(seed{version: "1.2.3"}), ""))).To(BeEmpty())
		r.keepData()
		Expect(boot(required(r.bundleFile(seed{version: "1.3.0"}), ""))).To(BeEmpty())
		Expect(r.version()).To(Equal("1.3.0"))
		refused("off", "disable")
	})

	It("protects nothing that was not installed", func() {
		failures := boot(required(filepath.Join(r.dir, "missing.zip"), ""))
		Expect(failures).To(HaveLen(1))
		_, err := submit("rm", "uninstall")
		Expect(err).To(MatchError(addons.ErrConflict))
	})

	DescribeTable("does not protect an add-on of another identity under the same ID",
		func(mine, theirs seed, who string) {
			// The add-on that holds the ID came by its own preinstall file.
			own := r.file(r.bundleFile(mine), mine.signer)
			if mine.library != "" {
				own.Addons[0].Library.ID, own.Addons[0].Library.URL = mine.library, mine.url
			}
			Expect(boot(own)).To(BeEmpty())
			Expect(boot(required(r.bundleFile(theirs), who))).NotTo(BeEmpty())
			req, stop := view()
			Expect(req).To(BeFalse())
			Expect(stop).To(BeTrue())
			_, err := submit("rm", "uninstall")
			Expect(err).NotTo(HaveOccurred())
		},
		Entry("another signer", seed{version: "1.2.3", signer: "other@example.invalid"}, seed{version: "1.3.0"}, ""),
		Entry("another library", seed{version: "1.2.3", library: "elsewhere", url: "oci://registry.example/other:latest"}, seed{version: "1.3.0"}, ""),
	)

	It("is not replaced by a file of another identity, which would unlock it", func() {
		Expect(boot(required(r.bundleFile(seed{version: "1.2.3"}), ""))).To(BeEmpty())
		r.manager.SetUploads(&uploads.Store{Root: filepath.Join(r.dir, "owner", "uploads")})
		manifest, err := json.Marshal(map[string]any{"schemaVersion": 1, "id": addonID, "version": "9.0.0", "executable": "bin/sample", "os": "linux", "arch": "amd64",
			"host": map[string]int{"min": 1, "max": 2}, "api": map[string]uint64{"min": contract.HostAPIVersion, "max": contract.HostAPIVersion},
			"protocol": map[string]int{"min": 1, "max": 1}, "dataFormat": map[string]int{"min": 1, "max": 2}, "capabilities": map[string]any{"service": true}})
		Expect(err).NotTo(HaveOccurred())
		var zip bytes.Buffer
		Expect(zipformat.Write(&zip, addonID, "9.0.0", "linux", "amd64", "bin/sample", []zipformat.Entry{
			{Name: "manifest.json", Data: manifest}, {Name: "bin/sample", Data: []byte("other"), Exec: true},
		})).To(Succeed())
		id, _, err := r.manager.FileBegin(ctx, admin, "other.zip")
		Expect(err).NotTo(HaveOccurred())
		Expect(r.manager.FileChunk(ctx, admin, id, 0, zip.Bytes())).To(Succeed())
		file, err := r.manager.FileFinish(ctx, admin, id)
		Expect(err).NotTo(HaveOccurred())
		st, err := r.manager.Submit(ctx, admin, addons.LifecycleCommand{OperationID: "swap", AddonID: addonID, Action: "upgrade",
			SourceID: zipformat.SourceID, Version: file.FileID, Approval: &addons.HostApproval{Digest: "sha256:" + file.SHA256}})
		Expect(err).To(MatchError(addons.ErrOperationFailed))
		Expect(st.FailureCode).To(Equal("required_by_deployment"))
		Expect(r.version()).To(Equal("1.2.3"))
		found, err := filepath.Glob(filepath.Join(r.dir, "owner", "packages", "stage-*"))
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeEmpty())
	})
})
