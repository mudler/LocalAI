package config

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The worker pool configuration", func() {
	It("is off by default and asks for nothing", func() {
		o := &ApplicationConfig{}
		Expect(o.WorkerPoolEnabled()).To(BeFalse())
		Expect(o.ValidateWorkerPool()).To(Succeed())
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
	})

	It("is on with --accept-workers and a data path", func() {
		o := &ApplicationConfig{DataPath: "/data"}
		WithAcceptWorkers(o)
		Expect(o.WorkerPoolEnabled()).To(BeTrue())
		Expect(o.ValidateWorkerPool()).To(Succeed())
	})

	It("is refused together with distributed mode, and never counts as a pool there", func() {
		o := &ApplicationConfig{DataPath: "/data"}
		WithAcceptWorkers(o)
		o.Distributed.Enabled = true
		Expect(o.ValidateWorkerPool()).To(MatchError(ErrAcceptWorkersWithDistributed))
		Expect(o.WorkerPoolEnabled()).To(BeFalse())
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
	})

	It("is refused with no data path", func() {
		o := &ApplicationConfig{}
		WithAcceptWorkers(o)
		Expect(o.ValidateWorkerPool()).To(MatchError(ErrAcceptWorkersNeedsDataPath))
	})

	It("needs the local operator for a join token only when authentication is off", func() {
		o := &ApplicationConfig{DataPath: "/data"}
		WithAcceptWorkers(o)
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeTrue())
		o.Auth.Enabled = true
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
	})

	It("leaves distributed mode alone", func() {
		o := &ApplicationConfig{}
		o.Distributed.Enabled = true
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
		o.Auth.Enabled = true
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
	})
})

var _ = Describe("The auto mode of the worker pool", func() {
	var o *ApplicationConfig

	BeforeEach(func() {
		o = &ApplicationConfig{DataPath: filepath.Join(GinkgoT().TempDir(), "data")}
		WithAcceptWorkersAuto(o)
	})

	DescribeTable("reads --accept-workers",
		func(value string, auto, on, fails bool) {
			gotAuto, gotOn, err := ParseAcceptWorkers(value)
			if fails {
				Expect(err).To(HaveOccurred())
				return
			}
			Expect(err).ToNot(HaveOccurred())
			Expect([]bool{gotAuto, gotOn}).To(Equal([]bool{auto, on}))
		},
		Entry("empty is auto", "", true, false, false),
		Entry("auto", "auto", true, false, false),
		Entry("Auto with spaces", " Auto ", true, false, false),
		Entry("true", "true", false, true, false),
		Entry("1 as the old boolean flag read it", "1", false, true, false),
		Entry("false", "false", false, false, false),
		Entry("anything else", "maybe", false, false, true),
	)

	It("is on for the pool when the data path can be written, and makes nothing to find out", func() {
		Expect(o.WorkerPoolEnabled()).To(BeTrue())
		Expect(o.WorkerPoolState()).To(Equal(WorkerPoolAuto))
		Expect(o.WorkerPoolReason()).To(BeEmpty())
		Expect(o.ValidateWorkerPool()).To(Succeed())
		Expect(o.DataPath).ToNot(BeADirectory())
	})

	It("stays off in distributed mode, with a reason", func() {
		o.Distributed.Enabled = true
		Expect(o.WorkerPoolEnabled()).To(BeFalse())
		Expect(o.WorkerPoolState()).To(Equal(WorkerPoolOff))
		Expect(o.WorkerPoolReason()).To(Equal(WorkerPoolReasonDistributed))
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
	})

	It("stays off with no data path, or one that cannot be written, with a reason", func() {
		o.DataPath = ""
		Expect(o.WorkerPoolState()).To(Equal(WorkerPoolOff))
		Expect(o.WorkerPoolReason()).To(Equal(WorkerPoolReasonNoDataPath))

		readOnly := GinkgoT().TempDir()
		Expect(os.Chmod(readOnly, 0o500)).To(Succeed())
		DeferCleanup(func() { _ = os.Chmod(readOnly, 0o700) })
		o.DataPath = filepath.Join(readOnly, "data")
		Expect(o.WorkerPoolState()).To(Equal(WorkerPoolOff))
		Expect(o.WorkerPoolReason()).To(Equal(WorkerPoolReasonNoDataPath))
	})

	It("keeps the admission rule of a pool with authentication off", func() {
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeTrue())
		o.Auth.Enabled = true
		Expect(o.WorkerAdmissionNeedsLocalOperator()).To(BeFalse())
	})

	It("leaves true as it was, and false off", func() {
		on := &ApplicationConfig{}
		WithAcceptWorkers(on)
		Expect(on.WorkerPoolState()).To(Equal(WorkerPoolOn))
		on.Distributed.Enabled = true
		Expect(on.WorkerPoolState()).To(Equal(WorkerPoolOff))
		Expect(on.ValidateWorkerPool()).To(MatchError(ErrAcceptWorkersWithDistributed))

		off := &ApplicationConfig{DataPath: o.DataPath}
		Expect(off.WorkerPoolState()).To(Equal(WorkerPoolOff))
		Expect(off.WorkerPoolEnabled()).To(BeFalse())
		Expect(off.WorkerPoolReason()).To(BeEmpty())
	})
})
