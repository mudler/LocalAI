package loadoutcome_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/loadoutcome"
	"github.com/mudler/LocalAI/core/services/testutil"
)

var _ = Describe("Load outcomes", func() {
	var s *loadoutcome.Service

	BeforeEach(func() {
		var err error
		s, err = loadoutcome.New(context.Background(), nil)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(s.Close)
	})

	It("keeps a failure per model and worker, and a success clears only its own", func() {
		s.Record(loadoutcome.Outcome{Model: "m", NodeID: "a"}, errors.New("no room"))
		s.Record(loadoutcome.Outcome{Model: "m", NodeID: "b"}, errors.New("no file"))
		s.Record(loadoutcome.Outcome{Model: "m", NodeID: "a"}, nil)

		got := map[string]loadoutcome.Outcome{}
		for _, o := range s.List() {
			got[o.NodeID] = o
		}
		Expect(got).To(HaveLen(2))
		Expect(got["a"].Status).To(Equal(loadoutcome.StatusLoaded))
		Expect(got["a"].Error).To(BeEmpty())
		Expect(got["b"].Status).To(Equal(loadoutcome.StatusFailed))
		Expect(got["b"].Error).To(Equal("no file"))
	})

	It("lists the newest first", func() {
		s.Record(loadoutcome.Outcome{Model: "old"}, nil)
		time.Sleep(2 * time.Millisecond)
		s.Record(loadoutcome.Outcome{Model: "new"}, nil)
		Expect(s.List()[0].Model).To(Equal("new"))
	})

	It("dismisses the failure the caller saw, and a new failure shows again", func() {
		s.Record(loadoutcome.Outcome{Model: "m"}, errors.New("x"))
		// The time makes a round trip through JSON, as it does in the browser.
		raw, err := json.Marshal(s.List()[0])
		Expect(err).ToNot(HaveOccurred())
		var seen loadoutcome.Outcome
		Expect(json.Unmarshal(raw, &seen)).To(Succeed())

		Expect(s.Dismiss("m", "", seen.EndedAt)).To(Succeed())
		Expect(s.List()[0].Dismissed).To(BeTrue())
		Expect(s.List()[0].Error).To(Equal("x"), "the log still explains a dismissed failure")

		time.Sleep(2 * time.Millisecond)
		s.Record(loadoutcome.Outcome{Model: "m"}, errors.New("y"))
		Expect(s.List()[0].Dismissed).To(BeFalse())
		Expect(s.Dismiss("m", "", seen.EndedAt)).To(MatchError(loadoutcome.ErrReplaced))
	})

	It("has nothing to dismiss for a loaded or an unknown model", func() {
		s.Record(loadoutcome.Outcome{Model: "m"}, nil)
		Expect(s.Dismiss("m", "", time.Now())).To(MatchError(loadoutcome.ErrNotFound))
		Expect(s.Dismiss("other", "", time.Now())).To(MatchError(loadoutcome.ErrNotFound))
	})

	It("bounds the error text", func() {
		s.Record(loadoutcome.Outcome{Model: "m"}, errors.New(strings.Repeat("é", 10000)))
		Expect(len(s.List()[0].Error)).To(BeNumerically("<", 4200))
	})

	It("shows a failure and its dismissal on every frontend", func() {
		bus := testutil.NewFakeBus()
		one, err := loadoutcome.New(context.Background(), bus)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(one.Close)
		two, err := loadoutcome.New(context.Background(), bus)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(two.Close)

		one.Record(loadoutcome.Outcome{Model: "m", NodeID: "a", NodeName: "box"}, errors.New("no room"))
		Expect(two.List()).To(HaveLen(1))
		seen := two.List()[0]
		Expect(seen.Error).To(Equal("no room"))
		Expect(seen.NodeName).To(Equal("box"))

		Expect(two.Dismiss("m", "a", seen.EndedAt)).To(Succeed())
		Expect(one.List()[0].Dismissed).To(BeTrue())
	})
})
