// SPDX-License-Identifier: MIT
package gateway

import (
	"context"

	"github.com/mudler/LocalAI/core/services/addons"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func (f *fakeAccess) PreviewMove(ctx context.Context, sourceID, addonID, version string) (ReleaseAccess, error) {
	r, err := f.PreviewHostAccess(ctx, sourceID, addonID, version)
	r.Move = &addons.MovePreview{PreviousReceipt: "previous-1", FromOrigin: "Uploaded file", FromVersion: "0.9.0", ToSourceID: sourceID}
	return r, err
}

var _ = Describe("The move of an uploaded add-on to a library", func() {
	preview := func(f *hgFixture, move bool) HostGrantsPreviewView {
		GinkgoHelper()
		return data[HostGrantsPreviewView](f.svc.Serve(context.Background(), admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: "team", AddonID: "newone", Version: "1.0.0", Move: move})))
	}
	request := func(op string, v HostGrantsPreviewView, m *HostGrantsMove) HostGrantsInstallRequest {
		return HostGrantsInstallRequest{OperationID: op, Action: "upgrade", SourceID: "team", AddonID: "newone", Version: "1.0.0",
			Approve: HostGrantsApprove{Digest: v.Digest, Ops: []string{"workspace.materialize"}, Revision: v.Revision, Nonce: v.Nonce}, Move: m}
	}
	confirmed := &HostGrantsMove{PreviousReceipt: "previous-1", Confirm: true}
	install := func(f *hgFixture, ctx context.Context, r HostGrantsInstallRequest) error {
		_, err := f.svc.Serve(ctx, admin, call(HostGrantsInstall, r.OperationID, "", r))
		return err
	}

	It("shows where the data comes from and binds the install to it and to the reviewed library", func() {
		f := newHGFixture()
		v := preview(f, true)
		Expect(v.Move).NotTo(BeNil())
		Expect(v.Move.FromOrigin).To(Equal("Uploaded file"))
		Expect(v.Blanket.Applies).To(BeFalse())
		Expect(preview(f, false).Move).To(BeNil())

		Expect(install(f, human, request("m1", v, confirmed))).To(Succeed())
		Expect(f.mgr.submitted).To(HaveLen(1))
		Expect(f.mgr.submitted[0].Cmd.MoveFrom).To(Equal("previous-1"))
		Expect(f.mgr.submitted[0].Approval.ReviewedSourceID).To(Equal("team"))
		Expect(f.mgr.submitted[0].Approval.Digest).To(Equal(v.Digest))
	})

	It("refuses a move without the person's confirmation, tab, matching preview or previous package", func() {
		f := newHGFixture()
		v := preview(f, true)
		Expect(typeOf(install(f, human, request("m1", v, &HostGrantsMove{PreviousReceipt: "previous-1"})))).To(Equal(HostGrantsConfirmation))
		Expect(typeOf(install(f, context.Background(), request("m1", v, confirmed)))).To(Equal(HostGrantsNotHumanSurface))
		Expect(typeOf(install(f, human, request("m1", v, &HostGrantsMove{Confirm: true})))).To(Equal(HostGrantsInvalidRequest))
		Expect(typeOf(install(f, human, request("m2", v, &HostGrantsMove{PreviousReceipt: "another", Confirm: true})))).To(Equal(HostGrantsApprovalStale))
		// A plain preview approves no move, and a move preview no plain install.
		Expect(typeOf(install(f, human, request("m3", preview(f, false), confirmed)))).To(Equal(HostGrantsApprovalStale))
		Expect(typeOf(install(f, human, request("m4", preview(f, true), nil)))).To(Equal(HostGrantsApprovalStale))
		// The reviewed release cannot be swapped.
		other := request("m5", preview(f, true), confirmed)
		other.Version = "2.0.0"
		Expect(typeOf(install(f, human, other))).To(Equal(HostGrantsApprovalStale))
		file := request("m6", preview(f, true), confirmed)
		file.SourceID = "local-file"
		Expect(typeOf(install(f, human, file))).To(Equal(HostGrantsInvalidRequest))
		// A queued install carries no move.
		_, err := f.svc.Serve(human, admin, call(HostGrantsQueue, "m7", "", map[string]any{"operationId": "m7", "move": confirmed}))
		Expect(typeOf(err)).To(Equal(HostGrantsInvalidRequest))
		Expect(f.mgr.submitted).To(BeEmpty())
	})

	It("is refused while the host access is locked", func() {
		f := newHGFixture(func(c *HostGrantsConfig) { c.Locked, c.LockedReason = true, LockedNoAuth })
		_, err := f.svc.Serve(context.Background(), admin, call(HostGrantsPreview, "", "", HostGrantsPreviewRequest{SourceID: "team", AddonID: "newone", Version: "1.0.0", Move: true}))
		Expect(typeOf(err)).To(Equal(HostGrantsLocked))
		v := preview(f, false)
		Expect(typeOf(install(f, human, request("m1", v, confirmed)))).To(Equal(HostGrantsLocked))
		Expect(f.mgr.submitted).To(BeEmpty())
	})
})
