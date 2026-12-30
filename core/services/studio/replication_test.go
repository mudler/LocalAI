// SPDX-License-Identifier: MIT

package studio

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Replication admission", func() {
	It("rejects new work and skips scheduled passes before touching the stores", func() {
		pause := errors.New("replication overdue")
		ctx := context.Background()
		s := &Service{d: Deps{AdmitMutation: func() error { return pause }}}
		_, err := s.Send(ctx, "user", "chat", "test")
		Expect(err).To(MatchError(pause))
		j := &Jobs{svc: s}
		_, err = j.execute(ctx, "user", "", "task", RunRequest{})
		Expect(err).To(MatchError(pause))
		_, err = (&Workflows{svc: s}).RunWorkflow(ctx, "user", "flow", nil)
		Expect(err).To(MatchError(pause))
		Expect(j.Sweep(ctx)).To(Succeed())
		Expect((&Loops{svc: s}).Pass(ctx)).To(Succeed())
		Expect((&Triggers{svc: s}).Pass(ctx)).To(Succeed())
		Expect((&Handovers{svc: s}).Pass(ctx)).To(Succeed())
	})
})
