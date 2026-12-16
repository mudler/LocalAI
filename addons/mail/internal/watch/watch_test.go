// SPDX-License-Identifier: MIT
package watch_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	mail "github.com/mudler/LocalAI/addons/mail"
	"github.com/mudler/LocalAI/addons/mail/internal/account"
	"github.com/mudler/LocalAI/addons/mail/internal/dial"
	"github.com/mudler/LocalAI/addons/mail/internal/watch"
	"github.com/mudler/LocalAI/addons/mail/mailtest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/eventconformance"
	"github.com/mudler/LocalAI/pkg/addons/sdk/events"
)

func rig() (*mailtest.IMAP, *events.Watcher, string) {
	GinkgoHelper()
	ca := mailtest.NewCA()
	srv := mailtest.NewIMAP(ca, mailtest.ModeTLS)
	DeferCleanup(srv.Close)
	srv.AddUser("ann", "pw")
	cred, err := account.Account{Version: 1, Address: "ann@example.com", Username: "ann", Password: "pw",
		IMAP: account.Endpoint{Host: "127.0.0.1", Port: srv.Port, Security: account.TLS},
		SMTP: account.Endpoint{Host: "127.0.0.1", Port: 587, Security: account.StartTLS}}.Encode()
	Expect(err).NotTo(HaveOccurred())
	w, err := watch.New(dial.New(dial.Options{Ports: []int{srv.Port}, RootCAs: ca.Pool(), TreatAsPublic: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, Timeout: 5 * time.Second}))
	Expect(err).NotTo(HaveOccurred())
	return srv, w, cred
}

// credentialed sets the credential, as the host does.
type credentialed struct {
	w    *events.Watcher
	cred string
}

func (c credentialed) Events(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	req.Credential = c.cred
	return c.w.Events(ctx, req)
}

func poll(c credentialed, cursor string) contract.EventsResponse {
	GinkgoHelper()
	out, err := c.Events(context.Background(), contract.EventsRequest{Op: contract.EventsPollOp, Type: watch.EventType, Setup: map[string]string{"folder": "INBOX"}, Cursor: cursor})
	Expect(err).NotTo(HaveOccurred())
	return out
}

var _ = Describe("the watch of a mailbox", func() {
	eventconformance.Register(mail.Manifest, func() eventconformance.Subject {
		srv, w, cred := rig()
		srv.Deliver("ann", "INBOX", mailtest.Plain("old@example.org", "Old", "before"))
		n := 0
		return eventconformance.Subject{
			Events: credentialed{w, cred},
			Change: func(context.Context, string) error {
				n++
				srv.Deliver("ann", "INBOX", mailtest.Plain(fmt.Sprintf("new%d@example.org", n), "New", "body"))
				return nil
			},
			Setup: map[string]map[string]string{watch.EventType: {"folder": "INBOX"}},
		}
	})

	It("reports new messages in order, leaves them unseen and resets on a new UIDVALIDITY", func() {
		srv, w, cred := rig()
		c := credentialed{w, cred}
		start := poll(c, "")
		srv.Deliver("ann", "INBOX", mailtest.WithAttachments("files@example.org"))
		got := poll(c, start.Cursor)
		Expect(got.Events).To(HaveLen(1))
		var p struct {
			Message struct {
				From    struct{ Address, Name string }
				Subject string
				Snippet string
				Has     bool     `json:"has_attachment"`
				Files   []string `json:"attachment_names"`
			}
		}
		Expect(json.Unmarshal(got.Events[0].Payload, &p)).To(Succeed())
		m := p.Message
		Expect(m.From.Address).To(Equal("bob@example.org"))
		Expect(m.Subject).To(Equal("Files"))
		Expect(m.Snippet).To(Equal("See the files."))
		Expect(m.Has).To(BeTrue())
		Expect(len(m.Files)).To(BeNumerically(">=", 2))
		Expect(m.Files[0]).To(Equal("notes.txt"))
		Expect(srv.UnseenCount("ann", "INBOX")).To(BeNumerically("==", 1), "the poll marked the message as seen")

		By("giving the oldest first when there is more than one poll holds, the rest next time")
		for i := range contract.MaxPollEvents + 3 {
			srv.Deliver("ann", "INBOX", mailtest.Plain(fmt.Sprintf("m%d@example.org", i), "Many", "x"))
		}
		first := poll(c, got.Cursor)
		rest := poll(c, first.Cursor)
		Expect(first.Events).To(HaveLen(contract.MaxPollEvents))
		Expect(rest.Events).To(HaveLen(3))

		srv.Renumber("ann", "INBOX")
		srv.Deliver("ann", "INBOX", mailtest.Plain("after@example.org", "After", "x"))
		lost := poll(c, rest.Cursor)
		Expect(lost.Reset).To(BeTrue(), "a new UIDVALIDITY gave %+v", lost)
		Expect(lost.Events).To(BeEmpty())
		Expect(lost.Cursor).NotTo(Equal(rest.Cursor))
		srv.Deliver("ann", "INBOX", mailtest.Plain("next@example.org", "Next", "x"))
		Expect(poll(c, lost.Cursor).Events).To(HaveLen(1))
	})

	It("describes the folders", func() {
		srv, w, cred := rig()
		srv.Mailbox("ann", "Invoices")
		out, err := credentialed{w, cred}.Events(context.Background(), contract.EventsRequest{Op: contract.EventsDescribeOp, Type: watch.EventType})
		Expect(err).NotTo(HaveOccurred())
		var names []string
		for _, ch := range out.Choices["folder"] {
			names = append(names, ch.ID)
		}
		Expect(names).To(ConsistOf("INBOX", "Invoices"))
	})
})
