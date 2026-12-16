// SPDX-License-Identifier: MIT
package portable

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/addons/calendar/internal/store"
	. "github.com/onsi/gomega"
)

func Check(write bool, dir string) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(dir, "calendar"))
	Expect(err).NotTo(HaveOccurred())
	defer func() { Expect(s.Close()).To(Succeed()) }()

	if write {
		Expect(s.SetZone(ctx, "a", "Europe/Rome")).To(Succeed())
		title, start := "Dinner", "2026-11-02T18:00"
		e, err := s.Create(ctx, "a", store.Input{Title: &title, Start: &start, Repeat: &store.Repeat{Freq: "daily"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(s.SkipOccurrence(ctx, "a", e.ID, "2026-11-03")).To(Succeed())
		return
	}
	Expect(s.All(ctx, "a")).To(BeEmpty())
	Expect(s.Zone(ctx, "b")).To(Equal("Europe/Rome"))
	events, err := s.All(ctx, "b")
	Expect(err).NotTo(HaveOccurred())
	Expect(events).To(HaveLen(1))
	Expect(events[0].Title).To(Equal("Dinner"))
	Expect(s.Skipped(ctx, "b", events[0].ID)).To(Equal([]string{"2026-11-03"}))

}
