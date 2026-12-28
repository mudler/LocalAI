package workerregistry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A frontend that refuses a registration says why. The worker keeps the
// status and the message, so a worker inside a server can show the reason
// and stop on a refusal that would come again.
var _ = Describe("A registration that the frontend refuses", func() {
	refuse := func(status int, body string) error {
		GinkgoHelper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		DeferCleanup(srv.Close)
		c := &RegistrationClient{FrontendURL: srv.URL}
		_, err := c.RegisterFull(context.Background(), map[string]any{"name": "w"})
		Expect(err).To(HaveOccurred())
		return err
	}

	It("keeps the status and the message of a node error", func() {
		err := refuse(http.StatusConflict, `{"error":{"code":409,"message":"this instance is a worker of the instance that joins","type":"node_error"}}`)
		var r *RegistrationRefused
		Expect(errors.As(err, &r)).To(BeTrue())
		Expect(r.Status).To(Equal(http.StatusConflict))
		Expect(r.Message).To(Equal("this instance is a worker of the instance that joins"))
		Expect(r.Permanent()).To(BeTrue())
		Expect(err.Error()).To(Equal("registration failed with status 409: this instance is a worker of the instance that joins"))
	})

	It("reads a flat error and keeps the old text when there is no message", func() {
		var r *RegistrationRefused
		Expect(errors.As(refuse(http.StatusUnauthorized, `{"error":"invalid join token"}`), &r)).To(BeTrue())
		Expect(r.Message).To(Equal("invalid join token"))
		Expect(refuse(http.StatusServiceUnavailable, `not json`).Error()).To(Equal("registration failed with status 503"))
	})

	It("does not treat a busy or failing frontend as a final answer", func() {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
			Expect((&RegistrationRefused{Status: status}).Permanent()).To(BeFalse(), "%d", status)
		}
	})

	It("keeps a long message of another machine short and on one line", func() {
		var r *RegistrationRefused
		Expect(errors.As(refuse(http.StatusForbidden, `{"message":"line one\nline two `+strings.Repeat("x", 2000)+`"}`), &r)).To(BeTrue())
		Expect(r.Message).ToNot(ContainSubstring("\n"))
		Expect(len(r.Message)).To(BeNumerically("<=", maxRefusalMessage))
	})
})
