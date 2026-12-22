package store_test

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/store/storetest"
)

var _ = Describe("the traces of the JSON store on disk", func() {
	var (
		ctx  context.Context
		dir  string
		s    store.Store
		turn = func(n int) session.TurnTrace {
			return session.TurnTrace{Turn: n, Segments: []session.TraceStep{{
				Messages: []openai.ChatCompletionMessage{{Role: "user", Content: "x"}},
			}}}
		}
		folder = func() string {
			return filepath.Join(dir, "chats", base64.RawURLEncoding.EncodeToString([]byte("c1"))+".trace")
		}
		files = func() []string {
			es, err := os.ReadDir(folder())
			Expect(err).NotTo(HaveOccurred())
			var out []string
			for _, e := range es {
				out = append(out, e.Name())
			}
			return out
		}
	)

	BeforeEach(func() {
		ctx, dir = context.Background(), GinkgoT().TempDir()
		var err error
		s, err = store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		newChat(s, "c1")
		for n := 1; n <= 3; n++ {
			_, err := s.AppendEntry(ctx, "c1", session.Entry{Turn: n, Role: session.RoleUser, Text: "x"})
			Expect(err).NotTo(HaveOccurred())
			Expect(s.PutTrace(ctx, "alice", "c1", turn(n))).To(Succeed())
		}
	})

	It("keeps one file per turn, so a write touches one turn", func() {
		Expect(files()).To(ConsistOf("1.json", "2.json", "3.json"))
		before, err := os.Stat(filepath.Join(folder(), "1.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(s.PutTrace(ctx, "alice", "c1", turn(2))).To(Succeed())
		after, err := os.Stat(filepath.Join(folder(), "1.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(os.SameFile(before, after)).To(BeTrue())
	})

	It("removes the files of the turns that a truncate cuts, and the folder with the chat", func() {
		Expect(s.TruncateEntries(ctx, "alice", "c1", 1)).To(Succeed())
		Expect(files()).To(ConsistOf("1.json"))
		Expect(s.DeleteChat(ctx, "alice", "c1")).To(Succeed())
		Expect(folder()).NotTo(BeADirectory())
	})

	It("keeps the floor of the removed turns after a reopen", func() {
		Expect(s.TruncateEntries(ctx, "alice", "c1", 1)).To(Succeed())
		again, err := store.NewJSON(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(again.PutTrace(ctx, "alice", "c1", turn(3))).To(Succeed())
		got, err := storetest.Traces(ctx, again, "alice", "c1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
	})

	It("reads the other turns when the file of one is damaged", func() {
		Expect(os.WriteFile(filepath.Join(folder(), "2.json"), []byte("{"), 0o600)).To(Succeed())
		got, err := storetest.Traces(ctx, s, "alice", "c1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]session.TurnTrace{turn(1), turn(3)}))
		_, ok, err := s.TurnTrace(ctx, "alice", "c1", 2)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
		one, ok, err := s.TurnTrace(ctx, "alice", "c1", 3)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(one).To(Equal(turn(3)))
	})
})
