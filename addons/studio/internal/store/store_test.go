// SPDX-License-Identifier: MIT
package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
)

func entry(id, typ string, created int64) store.Entry {
	return store.Entry{ID: id, Type: typ, CreatedAt: created,
		Entry: json.RawMessage(fmt.Sprintf(`{"id":%q,"prompt":"a lighthouse at dusk","model":"m","params":{},"results":[{"url":"/generated-images/%s.png"}]}`, id, id))}
}

func ids(entries []store.Entry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

func deadIDs(dead []store.Tombstone) []string {
	out := []string{}
	for _, t := range dead {
		out = append(out, t.ID)
	}
	return out
}

var _ = Describe("studio history store", func() {
	var (
		st  *store.Store
		ctx = context.Background()
	)
	BeforeEach(func() {
		var err error
		st, err = store.Open(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		st.Now = func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC) }
		DeferCleanup(func() { _ = st.Close() })
	})

	list := func(owner, typ string) ([]store.Entry, []store.Tombstone) {
		GinkgoHelper()
		entries, dead, err := st.List(ctx, owner, typ, 0)
		Expect(err).NotTo(HaveOccurred())
		return entries, dead
	}

	It("saves, lists newest first and counts versions", func() {
		a, err := st.Put(ctx, "ann", entry("a", "image", 1))
		Expect(err).NotTo(HaveOccurred())
		Expect(a.Version).To(Equal(int64(1)))
		Expect(a.UpdatedAt).To(Equal(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).UnixMilli()), "a zero time is the time of the save")
		_, err = st.Put(ctx, "ann", entry("b", "image", 2))
		Expect(err).NotTo(HaveOccurred())

		changed := entry("a", "image", 0)
		changed.Entry = json.RawMessage(`{"prompt": "a lighthouse at dawn"}`)
		up, err := st.Put(ctx, "ann", changed)
		Expect(err).NotTo(HaveOccurred())
		Expect(up.Version).To(Equal(int64(2)))
		Expect(up.CreatedAt).To(Equal(int64(1)), "an update without a time keeps the first one")

		entries, dead := list("ann", "image")
		Expect(ids(entries)).To(Equal([]string{"b", "a"}))
		Expect(string(entries[1].Entry)).To(Equal(`{"prompt":"a lighthouse at dawn"}`))
		Expect(dead).To(BeEmpty())
		other, _ := list("ann", "video")
		Expect(other).To(BeEmpty())
	})

	It("keeps one owner's history from another owner", func() {
		_, err := st.Put(ctx, "ann", entry("a", "image", 1))
		Expect(err).NotTo(HaveOccurred())
		entries, dead := list("bob", "image")
		Expect(entries).To(BeEmpty())
		Expect(dead).To(BeEmpty())

		// The same id is another entry for another owner.
		_, err = st.Put(ctx, "bob", entry("a", "image", 5))
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Delete(ctx, "bob", "image", "a")).To(Succeed())
		_, err = st.Clear(ctx, "bob", "", 0)
		Expect(err).NotTo(HaveOccurred())
		entries, dead = list("ann", "image")
		Expect(ids(entries)).To(Equal([]string{"a"}))
		Expect(entries[0].CreatedAt).To(Equal(int64(1)))
		Expect(dead).To(BeEmpty())
	})

	It("survives a reopen of the file", func() {
		dir := GinkgoT().TempDir()
		a, err := store.Open(dir)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.Put(ctx, "ann", entry("a", "tts", 1))
		Expect(err).NotTo(HaveOccurred())
		Expect(a.Close()).To(Succeed())
		b, err := store.Open(dir)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = b.Close() })
		entries, _, err := b.List(ctx, "ann", "tts", 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids(entries)).To(Equal([]string{"a"}))
	})

	Describe("tombstones", func() {
		It("refuses a save after a delete instead of bringing the entry back", func() {
			_, err := st.Put(ctx, "ann", entry("a", "video", 1))
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Delete(ctx, "ann", "video", "a")).To(Succeed())
			_, err = st.Put(ctx, "ann", entry("a", "video", 1))
			Expect(err).To(MatchError(store.ErrDeleted))

			entries, dead := list("ann", "video")
			Expect(entries).To(BeEmpty())
			Expect(dead).To(HaveLen(1))
			Expect(dead[0].ID).To(Equal("a"))
			Expect(dead[0].Type).To(Equal("video"))
			Expect(dead[0].Version).To(Equal(int64(2)), "the delete is a write too")
			Expect(dead[0].DeletedAt).To(BeNumerically(">", 0))
		})

		It("records a delete that arrives before the first save", func() {
			Expect(st.Delete(ctx, "ann", "sound", "early")).To(Succeed())
			_, err := st.Put(ctx, "ann", entry("early", "sound", 1))
			Expect(err).To(MatchError(store.ErrDeleted))
			_, dead := list("ann", "sound")
			Expect(deadIDs(dead)).To(Equal([]string{"early"}))
		})

		It("treats a repeated delete as done", func() {
			_, err := st.Put(ctx, "ann", entry("a", "image", 1))
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Delete(ctx, "ann", "image", "a")).To(Succeed())
			Expect(st.Delete(ctx, "ann", "image", "a")).To(Succeed())
			_, dead := list("ann", "image")
			Expect(dead).To(HaveLen(1))
			Expect(dead[0].Version).To(Equal(int64(2)))
		})

		It("clears only the entries made up to the given time", func() {
			for _, e := range []store.Entry{entry("old", "image", 10), entry("edge", "image", 20), entry("later", "image", 30)} {
				_, err := st.Put(ctx, "ann", e)
				Expect(err).NotTo(HaveOccurred())
			}
			n, err := st.Clear(ctx, "ann", "image", 20)
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(Equal(2))
			images, dead := list("ann", "image")
			Expect(ids(images)).To(Equal([]string{"later"}))
			Expect(deadIDs(dead)).To(ConsistOf("old", "edge"))
		})

		It("clears one workspace without touching the others or another owner", func() {
			for _, e := range []store.Entry{entry("i1", "image", 1), entry("i2", "image", 2), entry("v1", "video", 3)} {
				_, err := st.Put(ctx, "ann", e)
				Expect(err).NotTo(HaveOccurred())
			}
			_, err := st.Put(ctx, "bob", entry("b1", "image", 4))
			Expect(err).NotTo(HaveOccurred())

			n, err := st.Clear(ctx, "ann", "image", 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(Equal(2))
			images, dead := list("ann", "image")
			Expect(images).To(BeEmpty())
			Expect(deadIDs(dead)).To(ConsistOf("i1", "i2"))
			videos, _ := list("ann", "video")
			Expect(ids(videos)).To(Equal([]string{"v1"}))
			bobs, _ := list("bob", "image")
			Expect(ids(bobs)).To(Equal([]string{"b1"}))

			n, err = st.Clear(ctx, "ann", "", 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(n).To(Equal(1))
			videos, _ = list("ann", "video")
			Expect(videos).To(BeEmpty())
			_, err = st.Put(ctx, "ann", entry("v1", "video", 3))
			Expect(err).To(MatchError(store.ErrDeleted))
		})
	})

	It("keeps an entry in the workspace of its first save", func() {
		_, err := st.Put(ctx, "ann", entry("a", "image", 1))
		Expect(err).NotTo(HaveOccurred())
		_, err = st.Put(ctx, "ann", entry("a", "video", 1))
		Expect(err).To(MatchError(store.ErrInvalid))
		videos, _ := list("ann", "video")
		Expect(videos).To(BeEmpty())
	})

	It("turns the oldest entries beyond the cap into tombstones", func() {
		for i := 0; i < store.MaxPerType+2; i++ {
			_, err := st.Put(ctx, "ann", entry(fmt.Sprintf("e%04d", i), "diarization", int64(i+1)))
			Expect(err).NotTo(HaveOccurred())
		}
		_, err := st.Put(ctx, "ann", entry("other", "image", 1))
		Expect(err).NotTo(HaveOccurred())
		entries, dead := list("ann", "diarization")
		Expect(entries).To(HaveLen(store.MaxList), "a list returns the newest entries only")
		Expect(entries[0].ID).To(Equal(fmt.Sprintf("e%04d", store.MaxPerType+1)))
		Expect(deadIDs(dead)).To(ConsistOf("e0000", "e0001"))
		_, err = st.Put(ctx, "ann", entry("e0000", "diarization", 1))
		Expect(err).To(MatchError(store.ErrDeleted), "a trimmed entry is not written back by a stale browser")
		images, _ := list("ann", "image")
		Expect(ids(images)).To(Equal([]string{"other"}))
	})

	It("keeps only the newest tombstones", func() {
		for i := 0; i < store.MaxTombstones+3; i++ {
			st.Now = func() time.Time { return time.UnixMilli(int64(1000 + i)) }
			Expect(st.Delete(ctx, "ann", "tts", fmt.Sprintf("d%04d", i))).To(Succeed())
		}
		_, dead := list("ann", "tts")
		Expect(dead).To(HaveLen(store.MaxTombstones))
		Expect(dead[0].ID).To(Equal(fmt.Sprintf("d%04d", store.MaxTombstones+2)))
		Expect(deadIDs(dead)).NotTo(ContainElement("d0000"))
	})

	It("refuses what is not a history entry", func() {
		bad := func(e store.Entry, text string) {
			GinkgoHelper()
			_, err := st.Put(ctx, "ann", e)
			Expect(err).To(MatchError(store.ErrInvalid))
			Expect(err.Error()).To(ContainSubstring(text))
		}
		e := entry("ok", "image", 1)
		e.ID = ""
		bad(e, "id")
		e.ID = "has space"
		bad(e, "id")
		e.ID = strings.Repeat("x", store.MaxID+1)
		bad(e, "id")
		bad(entry("ok", "threed", 1), "workspace")
		bad(entry("ok", "", 1), "workspace")
		e = entry("ok", "image", -1)
		bad(e, "time")
		for _, record := range []string{`null`, `[]`, `"text"`, `{`, ``} {
			e = entry("ok", "image", 1)
			e.Entry = json.RawMessage(record)
			bad(e, "JSON object")
		}
		e = entry("ok", "image", 1)
		e.Entry = json.RawMessage(`{"prompt":"` + strings.Repeat("p", store.MaxEntryBytes) + `"}`)
		bad(e, "bytes")
		Expect(st.Delete(ctx, "ann", "nope", "ok")).To(MatchError(store.ErrInvalid))
		Expect(st.Delete(ctx, "ann", "image", "")).To(MatchError(store.ErrInvalid))
		_, err := st.Clear(ctx, "ann", "nope", 0)
		Expect(err).To(MatchError(store.ErrInvalid))
		_, _, err = st.List(ctx, "ann", "nope", 0)
		Expect(err).To(MatchError(store.ErrInvalid))
	})
})
