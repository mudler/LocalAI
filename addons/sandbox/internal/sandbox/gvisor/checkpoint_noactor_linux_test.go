//go:build linux

package gvisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// noActorStore refuses every commit, as the add-on's store does when no
// request is being served.
type noActorStore struct {
	workspace.Store
	commits int
}

func (s *noActorStore) CommitUpper(context.Context, workspace.View, workspace.Actor, int64, workspace.UpperSource, workspace.UpperOptions) (workspace.ChangeSet, []workspace.Conflict, error) {
	s.commits++
	return workspace.ChangeSet{}, nil, fmt.Errorf("remote: %w", sandbox.ErrNoActor)
}

var _ = Describe("a checkpoint with no request to act for", func() {
	var (
		s     *sbx
		store *noActorStore
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		store = &noActorStore{}
		s = &sbx{b: &Backend{}, id: "ffffffffffff", dir: dir, env: sandbox.Env{Store: store}, st: state{CPUs: 1, Memory: 1 << 30, Disk: 1 << 30}}
		Expect(os.MkdirAll(filepath.Join(dir, "upper", "data"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "upper", "data", "left.txt"), []byte("not committed"), 0o600)).To(Succeed())
	})

	It("lets an idle suspend go on, and keeps the file for the next call to commit", func() {
		_, _, err := s.checkpoint(context.Background(), "Checkpoint before suspend", false, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(store.commits).To(Equal(1))
		Expect(s.st.Index).To(BeEmpty(), "the index must stay empty: a file it lists as committed is never sent by a later call")
		Expect(s.st.Own).To(BeEmpty())
		_, err = os.Stat(filepath.Join(s.dir, "upper", "data", "left.txt"))
		Expect(err).NotTo(HaveOccurred(), "the layer is the only copy")
	})

	It("still fails a checkpoint a person waits for", func() {
		_, _, err := s.checkpoint(context.Background(), "Checkpoint before refresh", true, false)
		Expect(errors.Is(err, sandbox.ErrNoActor)).To(BeTrue(), "%v", err)
	})
})
