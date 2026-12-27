package http

import (
	"fmt"
	"net/http"

	"github.com/mudler/LocalAI/pkg/promptmarkers"
	"github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("A request value refused below the handlers", func() {
	It("is answered 400", func() {
		for _, cause := range []error{utils.ErrInvalidModelName, promptmarkers.ErrRefused} {
			Expect(applyInvalidRequestValue(fmt.Errorf("loading: %w", cause), http.StatusInternalServerError)).To(Equal(http.StatusBadRequest))
		}
	})
	It("leaves other errors alone", func() {
		Expect(applyInvalidRequestValue(http.ErrAbortHandler, http.StatusInternalServerError)).To(Equal(http.StatusInternalServerError))
	})
})
