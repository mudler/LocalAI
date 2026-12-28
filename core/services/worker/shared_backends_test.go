package worker

import (
	"context"

	"github.com/mudler/LocalAI/core/services/workerctl"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A worker inside a server (Serve) uses the backends directory of the
// server, whose own models run from it. The frontend may install a backend
// there, but not delete, upgrade or roll one back.
var _ = Describe("A worker that shares the backends of its server", func() {
	var s *backendSupervisor
	BeforeEach(func() {
		s = &backendSupervisor{cfg: &Config{embedded: true}, processes: map[string]*backendProcess{}}
	})

	It("refuses to delete a backend", func() {
		reply := s.deleteBackend(context.Background(), workerctl.BackendDeleteRequest{Backend: "llama-cpp"})
		Expect(reply.Success).To(BeFalse())
		Expect(reply.Error).To(Equal(errSharedBackendsMsg))
	})

	It("refuses to upgrade or roll back a backend", func() {
		up := s.serveUpgrade(context.Background(), workerctl.BackendUpgradeRequest{Backend: "llama-cpp"}, nil)
		Expect(up.Success).To(BeFalse())
		Expect(up.Error).To(Equal(errSharedBackendsMsg))
		back := s.servePrevious(context.Background(), workerctl.BackendPreviousRequest{Backend: "llama-cpp", Action: workerctl.PreviousRollBack})
		Expect(back.Success).To(BeFalse())
		Expect(back.Error).To(Equal(errSharedBackendsMsg))
	})

	It("is not the case for a worker of its own", func() {
		Expect((&backendSupervisor{cfg: &Config{}}).sharesBackends()).To(BeFalse())
	})
})
