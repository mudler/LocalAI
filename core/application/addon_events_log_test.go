package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/xlog"
)

type noSubscribers struct{ *fakeEventAddons }

func (noSubscribers) Subscribers(context.Context, string, string) ([]string, error) {
	return nil, errors.New("the state is unreadable")
}

var _ = Describe("a failed lookup of the subscribers", func() {
	It("is logged", func() {
		var out bytes.Buffer
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(&out, nil), xlog.LogLevel("info")))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
		h := emitHarness(&fakeEventAddons{}, &fakeEventTriggers{})
		h.addons = func() eventAddons { return noSubscribers{&fakeEventAddons{}} }
		Expect(h.Emit(context.Background(), emitCall())).To(Succeed())
		Expect(out.String()).To(ContainSubstring("the state is unreadable"))
	})
})
