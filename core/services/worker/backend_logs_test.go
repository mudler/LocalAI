package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/model"
)

var _ = Describe("Reporting the backend processes", func() {
	var (
		logs *model.BackendLogStore
		fail error
		sent []any
		beat func()
	)

	BeforeEach(func() {
		logs, fail, sent = model.NewBackendLogStore(10), nil, nil
		send := newRunReporter(logs).wrap(func(_ context.Context, body map[string]any) error {
			sent = append(sent, body["backend_runs"])
			return fail
		})
		beat = func() { _ = send(context.Background(), map[string]any{}) }
	})

	It("sends the records at first, and then only after a change", func() {
		beat()
		beat()
		Expect(sent).To(HaveExactElements(BeEmpty(), BeNil()))
		Expect(sent[0]).ToNot(BeNil(), "an empty list says that there are no processes")
		logs.StartRun("m#0", "llama-cpp", 1)
		beat()
		beat()
		Expect(sent[2]).To(HaveLen(1))
		Expect(sent[3]).To(BeNil())
	})

	It("sends them again after a heartbeat that did not arrive", func() {
		fail = errors.New("no frontend")
		beat()
		fail = nil
		beat()
		beat()
		Expect(sent[1]).ToNot(BeNil())
		Expect(sent[2]).To(BeNil())
	})
})

var _ = Describe("The stored logs of a worker", func() {
	It("have one directory for each node name", func() {
		data := GinkgoT().TempDir()
		for _, name := range []string{"one", "two"} {
			logs := model.NewBackendLogStore(10)
			cfg := &Config{DataPath: data, NodeName: name, BackendLogsPersist: true}
			cfg.openBackendLogs(logs)
			Expect(logs.Storage().Persisted).To(BeTrue())
			logs.Close()
		}
		entries, err := os.ReadDir(filepath.Join(data, "worker-backend-logs"))
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(HaveLen(2))
	})
})
