//go:build linux

// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("acknowledgement of an unsigned file that asks for control", func() {
	const id = "fixture-distro"
	var (
		r *updateRig
		g *grantSim
	)
	BeforeEach(func() {
		r = newUpdateRig(false)
		r.m.SetUploads(&uploads.Store{Root: filepath.Join(r.cfg.Root, "uploads")})
		g = newGrantSim(r.m)
		r.m.installer.Host.FeatureLevel = contract.HostFeatureLevel
	})
	upload := func(version string, required, optional, hosts []string) FileView {
		GinkgoHelper()
		raw, e := os.ReadFile("../../../tests/addons/fixtures/packages/manifest.json")
		Expect(e).NotTo(HaveOccurred())
		m := map[string]any{}
		Expect(json.Unmarshal(raw, &m)).To(Succeed())
		m["id"], m["version"], m["os"] = id, version, "linux"
		caps := map[string]any{"service": true, "hostOperations": map[string]any{"required": required, "optional": optional}}
		if len(hosts) > 0 {
			m["featureLevel"], caps["credentialHosts"] = contract.CredentialHostsFeatureLevel, hosts
		}
		m["capabilities"] = caps
		mb, e := json.Marshal(m)
		Expect(e).NotTo(HaveOccurred())
		var b bytes.Buffer
		Expect(zipformat.Write(&b, id, version, "linux", "amd64", "bin/sample", []zipformat.Entry{
			{Name: "manifest.json", Data: mb}, {Name: "bin/sample", Data: []byte("executable " + version), Exec: true},
		})).To(Succeed())
		fid, _, e := r.m.FileBegin(ctx, actor, "fixture.zip")
		Expect(e).NotTo(HaveOccurred())
		data := b.Bytes()
		for off := 0; off < len(data); off += 1000 {
			Expect(r.m.FileChunk(ctx, actor, fid, int64(off), data[off:min(off+1000, len(data))])).To(Succeed())
		}
		v, e := r.m.FileFinish(ctx, actor, fid)
		Expect(e).NotTo(HaveOccurred())
		return v
	}
	submit := func(op, action string, v FileView, ack bool, ops ...string) error {
		_, e := r.m.Submit(ctx, actor, LifecycleCommand{OperationID: op, AddonID: id, Action: action, SourceID: zipformat.SourceID, Version: v.FileID,
			Approval: &HostApproval{Digest: "sha256:" + v.SHA256, Ops: ops, AcknowledgeUnsigned: ack}})
		return e
	}
	notAcknowledged := func(e error) {
		GinkgoHelper()
		var cause *FailureCause
		Expect(errors.As(e, &cause)).To(BeTrue(), "%v", e)
		Expect(cause.Code).To(Equal("unsigned_not_acknowledged"))
	}
	preview := func(v FileView) HostAccessRelease {
		GinkgoHelper()
		rel, e := r.m.PreviewRelease(WithFileOwner(ctx, actor.UserID), zipformat.SourceID, id, v.FileID)
		Expect(e).NotTo(HaveOccurred())
		return rel
	}

	DescribeTable("refuses the install without it",
		func(required, optional, hosts, ticked []string) {
			v := upload("1.0.0", required, optional, hosts)
			Expect(preview(v).AcknowledgeUnsignedRequired).To(BeTrue())
			notAcknowledged(submit("i1", "install", v, false, ticked...))
			Expect(g.staged).To(BeEmpty())
			Expect(r.m.journal.Addons[id].Installed).To(BeFalse())
			Expect(r.m.journal.Operations["i1"].Status.FailureCode).To(Equal("unsigned_not_acknowledged"))
			Expect(submit("i2", "install", v, true, ticked...)).To(Succeed())
		},
		Entry("a required privileged operation", []string{"credentials.set"}, nil, nil, []string{"credentials.set"}),
		Entry("an optional one left unticked", nil, []string{"credentials.status"}, nil, nil),
		Entry("a credential host", nil, []string{"credentials.set"}, []string{"registry.example.com"}, nil),
	)

	It("asks nothing of an unsigned file that wants no control", func() {
		v := upload("1.0.0", []string{"egress.check"}, nil, nil)
		Expect(preview(v).AcknowledgeUnsignedRequired).To(BeFalse())
		Expect(submit("i1", "install", v, false, "egress.check")).To(Succeed())
	})

	It("grants the privileged operation only with the acknowledgement and the tick", func() {
		v := upload("1.0.0", []string{"credentials.set"}, nil, nil)
		Expect(submit("i1", "install", v, true, "credentials.set")).To(Succeed())
		Expect(g.stagedOps("i1")).To(Equal([]string{"credentials.set"}))
	})

	It("asks again for a newer file that asks for more", func() {
		v := upload("1.0.0", []string{"credentials.set"}, nil, nil)
		Expect(submit("i1", "install", v, true, "credentials.set")).To(Succeed())
		next := upload("2.0.0", []string{"credentials.set"}, []string{"credentials.status"}, nil)
		notAcknowledged(submit("u1", "upgrade", next, false, "credentials.status"))
		Expect(r.m.journal.Addons[id].Generation).To(Equal(uint64(1)))
		Expect(submit("u2", "upgrade", next, true, "credentials.set", "credentials.status")).To(Succeed())
	})

	It("does not let the acknowledgement lift a deny rule", func() {
		g.deny["credentials.set"] = true
		v := upload("1.0.0", []string{"credentials.set"}, nil, nil)
		for op, ack := range map[string]bool{"i1": false, "i2": true} {
			var refusal *HostRequirementsRefusal
			Expect(errors.As(submit(op, "install", v, ack, "credentials.set"), &refusal)).To(BeTrue())
			Expect(refusal.Blocked()).To(BeTrue())
		}
	})

	It("grants nothing privileged from the blanket approval", func() {
		g.blanket = []string{"credentials.set"}
		v := upload("1.0.0", nil, []string{"credentials.set"}, nil)
		Expect(submit("i1", "install", v, true)).To(Succeed())
		Expect(g.stagedOps("i1")).To(BeEmpty())
		Expect(g.blanketCalls).To(BeZero())
	})

	It("counts the acknowledgement as part of the request", func() {
		a := LifecycleCommand{Approval: &HostApproval{}}
		Expect(a.same(LifecycleCommand{Approval: &HostApproval{AcknowledgeUnsigned: true}})).To(BeFalse())
	})
})
