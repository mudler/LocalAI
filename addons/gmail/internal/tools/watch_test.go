// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	gmail "github.com/mudler/LocalAI/addons/gmail"
	"github.com/mudler/LocalAI/addons/gmail/gmailtest"
	"github.com/mudler/LocalAI/addons/gmail/internal/gmailapi"
	"github.com/mudler/LocalAI/addons/gmail/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/eventconformance"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
)

// watched sets the credential and the resource list, as the host does.
type watched struct {
	w         *events.Watcher
	resources []string
}

func (h watched) Events(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	req.Credential, req.Resources = "tok", h.resources
	return h.w.Events(ctx, req)
}

func watchRig(resources ...string) (*gmailtest.Server, watched) {
	GinkgoHelper()
	srv := gmailtest.New()
	DeferCleanup(srv.Close)
	srv.AddToken("tok", "ann@example.com", gmailtest.ScopeReadonly)
	api := gmailapi.New()
	api.Base = srv.URL
	w, err := tools.New(api).Watcher()
	Expect(err).NotTo(HaveOccurred())
	return srv, watched{w, resources}
}

func arrive(srv *gmailtest.Server, subject string, labels ...string) {
	srv.AddMessage(gmailtest.Message{Labels: labels, Snippet: "Here it is &amp; more", Payload: &gmailtest.Part{MimeType: "multipart/mixed",
		Headers: []gmailtest.Header{{Name: "From", Value: "Sam <sam@example.org>"}, {Name: "To", Value: "ann@example.com"}, {Name: "Subject", Value: subject}},
		Parts: []*gmailtest.Part{{MimeType: "text/plain", Data: []byte("body")},
			{MimeType: "application/pdf", Filename: "invoice.pdf", AttachmentID: "a1", Data: []byte("x")}}}})
}

func (h watched) poll(setup, cursor string) (contract.EventsResponse, error) {
	return h.Events(context.Background(), contract.EventsRequest{Op: contract.EventsPollOp, Type: tools.MessageReceived,
		Setup: map[string]string{"label": setup}, Cursor: cursor})
}

var _ = Describe("the watch of messages", func() {
	eventconformance.Register(gmail.Manifest, func() eventconformance.Subject {
		srv, h := watchRig("ALL")
		arrive(srv, "old")
		return eventconformance.Subject{
			Events: h,
			Change: func(context.Context, string) error { arrive(srv, "new"); return nil },
			Setup:  map[string]map[string]string{tools.MessageReceived: {"label": "INBOX"}},
		}
	})

	It("reports new mail, pages it, resets on expired history and passes a rate limit on", func() {
		srv, h := watchRig("ALL")
		start, err := h.poll("ALL", "")
		Expect(err).NotTo(HaveOccurred())
		arrive(srv, "Invoice")
		arrive(srv, "mine", "SENT")
		arrive(srv, "junk", "SPAM")
		got, err := h.poll("ALL", start.Cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Events).To(HaveLen(1))
		var p struct {
			Message struct {
				From    struct{ Name, Address string }
				Subject string
				Snippet string
				Labels  []string
				Files   []string `json:"attachment_names"`
			}
		}
		Expect(json.Unmarshal(got.Events[0].Payload, &p)).To(Succeed())
		m := p.Message
		Expect(m.From.Address).To(Equal("sam@example.org"))
		Expect(m.Subject).To(Equal("Invoice"))
		Expect(m.Snippet).To(Equal("Here it is & more"))
		Expect(m.Labels).To(Equal([]string{"INBOX"}))
		Expect(m.Files).To(Equal([]string{"invoice.pdf"}))

		for range 120 {
			arrive(srv, "many")
		}
		cursor, total := got.Cursor, 0
		for range 3 {
			out, err := h.poll("ALL", cursor)
			Expect(err).NotTo(HaveOccurred())
			Expect(len(out.Events)).To(BeNumerically("<=", contract.MaxPollEvents))
			total, cursor = total+len(out.Events), out.Cursor
		}
		Expect(total).To(Equal(120))

		srv.ExpireHistory()
		lost, err := h.poll("ALL", cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(lost.Reset).To(BeTrue())
		Expect(lost.Events).To(BeEmpty())
		arrive(srv, "after")
		out, err := h.poll("ALL", lost.Cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Events).To(HaveLen(1))

		srv.Inject("/gmail/v1/users/me/history", 429, "rateLimitExceeded", "40", 1)
		_, err = h.poll("ALL", lost.Cursor)
		var limited *contract.ErrRateLimited
		Expect(errors.As(err, &limited)).To(BeTrue(), "rate limit gave %v", err)
		Expect(limited.Seconds()).To(BeNumerically("==", 40))
	})

	It("stays in the labels of the connection", func() {
		srv, h := watchRig("Work-Items")
		srv.AddLabel("L1", "Work Items")
		srv.AddLabel("L2", "Private")
		out, err := h.Events(context.Background(), contract.EventsRequest{Op: contract.EventsDescribeOp, Type: tools.MessageReceived})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Choices["label"]).To(HaveLen(1))
		Expect(out.Choices["label"][0].ID).To(Equal("L1"))
		for _, label := range []string{"L2", "ALL", "INBOX"} {
			_, err := h.poll(label, "")
			Expect(err).To(HaveOccurred(), "%s was allowed", label)
		}
		start, err := h.poll("L1", "")
		Expect(err).NotTo(HaveOccurred())
		arrive(srv, "other", "L2")
		arrive(srv, "ours", "L1")
		got, err := h.poll("L1", start.Cursor)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Events).To(HaveLen(1))
	})
})
