// SPDX-License-Identifier: MIT
package artifacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("per-user add-on access to artifacts", func() {
	bg := context.Background()

	It("answers a refused add-on like an unknown artifact, in status and download, on every call", func() {
		f := newFixture()
		art := f.ingest(f.alice, "op-1", "h1", "mine")
		var refused, down bool
		var asked []string
		f.arts.opts.Access = func(_ context.Context, actor contract.Actor, addonID string) error {
			asked = append(asked, actor.UserID+"/"+addonID)
			if down {
				return errors.New("permissions store down")
			}
			if refused {
				return fmt.Errorf("add-on not allowed: %w", gateway.ErrForbidden)
			}
			return nil
		}
		provider := f.arts.Gateway()
		_, err := provider.Status(bg, f.alice, art.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(asked).To(Equal([]string{"alice/sample"}))
		body, err := f.download(f.alice, art.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal("mine"))

		refused = true
		unknown := "a00000000000000000000000000000000"
		_, want := provider.Status(bg, f.alice, unknown)
		Expect(want).To(Equal(ErrNotFound))
		_, err = provider.Status(bg, f.alice, art.ID)
		Expect(err).To(Equal(want))
		var got bytes.Buffer
		began := false
		err = provider.Serve(bg, f.alice, art.ID, func(gateway.Artifact) error { began = true; return nil }, &got)
		Expect(err).To(Equal(want))
		Expect(began).To(BeFalse())
		Expect(got.Len()).To(BeZero())

		// A store that cannot answer is an outage: never a pass, never a refusal.
		refused, down = false, true
		_, err = provider.Status(bg, f.alice, art.ID)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(err).NotTo(MatchError(gateway.ErrForbidden))
		err = provider.Serve(bg, f.alice, art.ID, nil, &got)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(got.Len()).To(BeZero())

		down = false
		_, err = provider.Status(bg, f.alice, art.ID)
		Expect(err).NotTo(HaveOccurred())
	})

	It("does not tell a refused user that a transfer is still running", func() {
		f := newFixture()
		art, b, err := f.blockedStart(f.alice, "op-1", "h1", 10)
		Expect(err).NotTo(HaveOccurred())
		<-b.started
		f.arts.opts.Access = func(context.Context, contract.Actor, string) error { return gateway.ErrForbidden }
		err = f.arts.Gateway().Serve(bg, f.alice, art.ID, nil, &bytes.Buffer{})
		Expect(err).To(Equal(ErrNotFound))
		close(b.release)
		f.arts.opts.Access = nil
		f.settled(f.alice, art.ID)
	})

	It("does not cancel or describe a result of a refused add-on", func() {
		f := newFixture()
		done := f.ingest(f.alice, "op-1", "h1", "mine")
		running, b, err := f.blockedStart(f.alice, "op-2", "h2", 10)
		Expect(err).NotTo(HaveOccurred())
		<-b.started
		var answer error = gateway.ErrForbidden
		f.arts.opts.Access = func(context.Context, contract.Actor, string) error { return answer }
		got, err := f.arts.Cancel(bg, f.alice, running.ID)
		Expect(err).To(Equal(ErrNotFound))
		Expect(got).To(Equal(gateway.Artifact{}))
		desc, err := f.arts.Output(bg, f.alice, f.request("op-1"), "h1")
		Expect(err).To(Equal(ErrNotFound))
		Expect(desc).To(Equal(contract.OutputDescription{}))

		answer = errors.New("permissions store down")
		_, err = f.arts.Cancel(bg, f.alice, running.ID)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = f.arts.Output(bg, f.alice, f.request("op-1"), "h1")
		Expect(err).To(MatchError(gateway.ErrUnavailable))

		// The refused cancel left the transfer running.
		close(b.release)
		f.arts.opts.Access = nil
		Expect(f.settled(f.alice, running.ID).State).To(Equal(gateway.ArtifactComplete))
		desc, err = f.arts.Output(bg, f.alice, f.request("op-1"), "h1")
		Expect(err).NotTo(HaveOccurred())
		Expect(desc.Handle).To(Equal(done.ID))
	})
})
