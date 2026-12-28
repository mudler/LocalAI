package model

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	gogrpc "google.golang.org/grpc"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("HideBackendOutput", func() {
	It("hides the lines of one model's backend while a request holds it, and a moment after", func() {
		ml := &ModelLoader{}
		Expect(ml.outputLine("m", "prompt: secret")).To(Equal("prompt: secret"))
		release := ml.HideBackendOutput("m")
		Expect(ml.outputLine("m", "prompt: secret")).To(Equal(HiddenOutputLine))
		Expect(ml.outputLine("other", "prompt: other")).To(Equal("prompt: other"), "another backend is not hidden")
		second := ml.HideBackendOutput("m")
		release()
		release() // a second call changes nothing
		second()
		Expect(ml.outputLine("m", "late line")).To(Equal(HiddenOutputLine), "the grace covers the lines that arrive late")
		Eventually(func() string { return ml.outputLine("m", "after") }, 2*hiddenOutputGrace, 100*time.Millisecond).Should(Equal("after"))
	})
})

// blockingVAD holds a call open until the spec lets it go.
type blockingVAD struct {
	pb.UnimplementedBackendServer
	called, release chan struct{}
}

func (b *blockingVAD) VAD(context.Context, *pb.VADRequest) (*pb.VADResponse, error) {
	b.called <- struct{}{}
	<-b.release
	return &pb.VADResponse{}, nil
}

var _ = Describe("A call of a zero-retention request", func() {
	It("hides the output of the backend, whatever the call is and whoever makes it", func() {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		b := &blockingVAD{called: make(chan struct{}), release: make(chan struct{})}
		s := gogrpc.NewServer()
		pb.RegisterBackendServer(s, b)
		go func() { _ = s.Serve(lis) }()
		DeferCleanup(s.Stop)

		ml := &ModelLoader{}
		m := NewModel("m", lis.Addr().String(), nil)
		m.guard = ml.hideOutputOf("m")
		during := func(level privacy.Level) string {
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = m.GRPC(true, nil).VAD(privacy.WithLevel(context.Background(), level), &pb.VADRequest{})
			}()
			Eventually(b.called, "5s").Should(Receive())
			line := ml.outputLine("m", "text")
			b.release <- struct{}{}
			Eventually(done, "5s").Should(BeClosed())
			return line
		}
		Expect(during(privacy.Normal)).To(Equal("text"))
		Expect(during(privacy.MemoryOff)).To(Equal("text"))
		Expect(during(privacy.ZeroRetention)).To(Equal(HiddenOutputLine))
	})
})

var _ = Describe("followOutput", func() {
	It("removes what it read while the output is hidden, and only that", func() {
		path := filepath.Join(GinkgoT().TempDir(), "stderr")
		// As the process of a backend writes it.
		w, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = w.Close() }()
		var (
			mu     sync.Mutex
			hidden bool
			lines  []string
		)
		hide := func(h bool) { mu.Lock(); defer mu.Unlock(); hidden = h }
		got := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), lines...) }
		ended, done := make(chan struct{}), make(chan error, 1)
		go func() {
			done <- followOutput(path, ended, func() bool { mu.Lock(); defer mu.Unlock(); return hidden }, func(l string) {
				mu.Lock()
				defer mu.Unlock()
				lines = append(lines, l)
			})
		}()
		content := func() string { b, _ := os.ReadFile(path); return string(b) }

		_, _ = fmt.Fprintln(w, "before")
		Eventually(got, "5s").Should(Equal([]string{"before"}))
		Expect(content()).To(Equal("before\n"))

		hide(true)
		_, _ = fmt.Fprint(w, "secret\nsecret without an end")
		Eventually(content, "5s").Should(BeEmpty())
		hide(false)

		_, _ = fmt.Fprintln(w, "\nafter")
		Eventually(got, "5s").Should(ContainElement("after"))
		Expect(content()).NotTo(ContainSubstring("secret"))
		Expect(content()).To(ContainSubstring("after"))
		close(ended)
		Eventually(done, "5s").Should(Receive(BeNil()))
		Expect(strings.Count(strings.Join(got(), "\n"), "before")).To(Equal(1), "no line is read twice")
	})
})
