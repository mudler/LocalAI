// SPDX-License-Identifier: MIT
package portable

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/mudler/LocalAI/addons/studio/internal/store"
	. "github.com/onsi/gomega"
	"path/filepath"
)

func Check(write bool, dir string) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(dir, "history"))
	Expect(err).NotTo(HaveOccurred())
	defer func() { Expect(s.Close()).To(Succeed()) }()

	if write {
		for _, id := range []string{"keep", "gone"} {
			raw := fmt.Sprintf(`{"id":%q,"prompt":"lighthouse","model":"m","params":{},"results":[{"url":"/generated-images/example.png"}]}`, id)
			_, err := s.Put(ctx, "a", store.Entry{ID: id, Type: "image", CreatedAt: 1, Entry: json.RawMessage(raw)})
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(s.Delete(ctx, "a", "image", "gone")).To(Succeed())
		return
	}
	entries, dead, err := s.List(ctx, "a", "image", 10)
	Expect(err).NotTo(HaveOccurred())
	Expect(entries).To(BeEmpty())
	Expect(dead).To(BeEmpty())
	entries, dead, err = s.List(ctx, "b", "image", 10)
	Expect(err).NotTo(HaveOccurred())
	Expect(entries).To(HaveLen(1))
	Expect(entries[0].ID).To(Equal("keep"))
	Expect(dead).To(HaveLen(1))
	Expect(dead[0].ID).To(Equal("gone"))

}
