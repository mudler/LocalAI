// SPDX-License-Identifier: MIT
package reminders_test

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/reminders"
)

// calls counts what a pass asks, by method name.
type calls map[string]int

type passStore struct {
	reminders.Store
	n calls
}

func (s passStore) Settings(ctx context.Context) ([]reminders.Setting, error) {
	s.n["Settings"]++
	return s.Store.Settings(ctx)
}

func (s passStore) AllMarks(ctx context.Context) ([]reminders.Mark, error) {
	s.n["AllMarks"]++
	return s.Store.AllMarks(ctx)
}

func (s passStore) Resources(ctx context.Context) ([]reminders.ResourceRef, error) {
	s.n["Resources"]++
	return s.Store.Resources(ctx)
}

func (s passStore) Addons(ctx context.Context) ([]string, error) {
	s.n["Addons"]++
	return s.Store.Addons(ctx)
}

func (s passStore) Things(ctx context.Context, addon, resource string) ([]reminders.Thing, error) {
	s.n["Things"]++
	return s.Store.Things(ctx, addon, resource)
}

func (s passStore) Marks(ctx context.Context, user, addon, resource string) ([]reminders.Mark, error) {
	s.n["Marks"]++
	return s.Store.Marks(ctx, user, addon, resource)
}

func (s passStore) ResourceSettings(ctx context.Context, addon, resource string) ([]reminders.Setting, error) {
	s.n["ResourceSettings"]++
	return s.Store.ResourceSettings(ctx, addon, resource)
}

func (s passStore) ResourceMarks(ctx context.Context, addon, resource string) ([]reminders.Mark, error) {
	s.n["ResourceMarks"]++
	return s.Store.ResourceMarks(ctx, addon, resource)
}

type countingHost struct {
	*fakeHost
	n calls
}

func (h countingHost) Access(ctx context.Context, user, addon, resource string) (reminders.Access, error) {
	h.n["Access"]++
	return h.fakeHost.Access(ctx, user, addon, resource)
}

func (h countingHost) ResourceGone(ctx context.Context, addon, resource string) (bool, error) {
	h.n["ResourceGone"]++
	return h.fakeHost.ResourceGone(ctx, addon, resource)
}

func (h countingHost) Reminds(ctx context.Context, addon string) (bool, error) {
	h.n["Reminds"]++
	return h.fakeHost.Reminds(ctx, addon)
}

var _ = Describe("the cost of a pass", func() {
	const many = 50
	var (
		w *world
		n calls
	)
	BeforeEach(func() {
		w = newWorld()
		n = calls{}
		w.runner.Store = passStore{w.store, n}
		w.runner.Host = countingHost{w.host, n}
		for i := range many {
			w.put(note("1", at(20, 9, 0), func(t *reminders.Thing) { t.Resource = fmt.Sprintf("r%d", i) }))
		}
	})

	It("does not grow with the resources when nobody saved a setting", func() {
		w.pass(at(11, 7, 0))
		// The first pass looks at everything, once.
		Expect(n).To(Equal(calls{"Settings": 1, "AllMarks": 1, "Resources": 1, "Reminds": 1,
			"ResourceGone": many, "Things": many}))
		clear(n)
		for i := 1; i < 20; i++ {
			w.pass(at(11, 7, 0).Add(time.Duration(i) * 30 * time.Second))
		}
		Expect(n).To(Equal(calls{"Settings": 19, "AllMarks": 19}))
		clear(n)
		w.pass(at(11, 7, 10))
		Expect(n).To(HaveKeyWithValue("ResourceGone", many))
		Expect(n).To(HaveKeyWithValue("Things", many))
	})

	It("reads settings and marks once, and the things of a resource once, while nothing is due", func() {
		for i := range 10 {
			user := fmt.Sprintf("u%d", i)
			w.setting(user)
			w.setting(user, func(s *reminders.Setting) { s.Resource = "r2" })
		}
		w.pass(at(11, 7, 0))
		clear(n)
		w.pass(at(11, 7, 1))
		Expect(n).To(Equal(calls{"Settings": 1, "AllMarks": 1, "Reminds": 1, "ResourceGone": 2,
			"Access": 20, "Things": 2}))
	})
})
