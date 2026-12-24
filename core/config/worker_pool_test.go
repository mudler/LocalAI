package config

import (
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
