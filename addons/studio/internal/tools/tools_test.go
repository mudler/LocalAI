// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/studio/internal/store"
	"github.com/mudler/LocalAI/addons/studio/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func record(id string, created int64) map[string]any {
	return map[string]any{"id": id, "type": "image", "createdAt": created,
		"entry": map[string]any{"id": id, "prompt": "a lighthouse at dusk", "model": "m", "params": map[string]any{}, "results": []any{map[string]any{"url": "/generated-images/" + id + ".png"}}}}
}

var _ = Describe("studio tools", func() {
	var (
		rt  *tools.Runtime
		ctx = context.Background()
	)
	decode := func(raw json.RawMessage) map[string]any {
		GinkgoHelper()
		var out map[string]any
		Expect(json.Unmarshal(raw, &out)).To(Succeed())
		return out
	}
	read := func(user string, args map[string]any) map[string]any {
		GinkgoHelper()
		res, err := rt.Read(ctx, env(user, args))
		Expect(err).NotTo(HaveOccurred())
		return decode(res.Payload)
	}
	listIDs := func(user, typ string) ([]string, []string) {
		GinkgoHelper()
		out := read(user, map[string]any{"tool": "ui-history-list", "type": typ})
		Expect(out["ok"]).To(BeTrue())
		live, dead := []string{}, []string{}
		for _, e := range out["entries"].([]any) {
			live = append(live, e.(map[string]any)["id"].(string))
		}
		for _, t := range out["deleted"].([]any) {
			dead = append(dead, t.(map[string]any)["id"].(string))
		}
		return live, dead
	}
	BeforeEach(func() {
		st, err := store.Open(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		st.Now = func() time.Time { return time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC) }
		DeferCleanup(func() { _ = st.Close() })
		rt = tools.New(st)
	})

	It("saves a picture and lists it back with its version", func() {
		out := read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10), record("p2", 20)}})
		Expect(out["ok"]).To(BeTrue())
		Expect(out["saved"]).To(ConsistOf(map[string]any{"id": "p1", "version": 1.0}, map[string]any{"id": "p2", "version": 1.0}))
		Expect(out["deleted"]).To(BeEmpty())
		Expect(out["refused"]).To(BeEmpty())

		list := read("ann", map[string]any{"tool": "ui-history-list", "type": "image"})
		entries := list["entries"].([]any)
		Expect(entries).To(HaveLen(2))
		first := entries[0].(map[string]any)
		Expect(first["id"]).To(Equal("p2"))
		Expect(first["type"]).To(Equal("image"))
		Expect(first["version"]).To(Equal(1.0))
		Expect(first["entry"].(map[string]any)["prompt"]).To(Equal("a lighthouse at dusk"))
		Expect(list["cacheKey"]).To(Equal(tools.CacheKey("ann")))
	})

	It("keeps each owner's history apart, with a cache key of its own", func() {
		read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10)}})
		live, dead := listIDs("bob", "image")
		Expect(live).To(BeEmpty())
		Expect(dead).To(BeEmpty())
		Expect(read("bob", map[string]any{"tool": "ui-history-delete", "id": "p1", "type": "image"})["ok"]).To(BeTrue())
		Expect(read("bob", map[string]any{"tool": "ui-history-clear"})["cleared"]).To(Equal(0.0))
		live, _ = listIDs("ann", "image")
		Expect(live).To(Equal([]string{"p1"}))
		Expect(tools.CacheKey("ann")).NotTo(Equal(tools.CacheKey("bob")))
		Expect(tools.CacheKey("ann")).To(Equal(tools.CacheKey("ann")))
		Expect(tools.CacheKey("ann")).NotTo(ContainSubstring("ann"))
	})

	It("does not take the owner from the arguments", func() {
		read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10)}})
		out := read("bob", map[string]any{"tool": "ui-history-list", "type": "image", "owner": "ann"})
		Expect(out["ok"]).To(BeFalse())
	})

	It("deletes an entry for good: a later save of it is answered as deleted", func() {
		read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10), record("p2", 20)}})
		Expect(read("ann", map[string]any{"tool": "ui-history-delete", "id": "p1", "type": "image"})).To(Equal(map[string]any{"ok": true, "deleted": "p1"}))
		out := read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10), record("p3", 30)}})
		Expect(out["deleted"]).To(Equal([]any{"p1"}))
		Expect(out["saved"]).To(Equal([]any{map[string]any{"id": "p3", "version": 1.0}}))
		live, dead := listIDs("ann", "image")
		Expect(live).To(Equal([]string{"p3", "p2"}))
		Expect(dead).To(Equal([]string{"p1"}))
	})

	It("clears only what was made up to before, and refuses a negative one", func() {
		read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10), record("p2", 30)}})
		Expect(read("ann", map[string]any{"tool": "ui-history-clear", "type": "image", "before": 20})["cleared"]).To(Equal(1.0))
		live, dead := listIDs("ann", "image")
		Expect(live).To(Equal([]string{"p2"}))
		Expect(dead).To(Equal([]string{"p1"}))
		Expect(read("ann", map[string]any{"tool": "ui-history-clear", "before": -1})["ok"]).To(BeFalse())
	})

	It("clears one workspace, or all of them", func() {
		video := record("v1", 5)
		video["type"] = "video"
		read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10), video}})
		Expect(read("ann", map[string]any{"tool": "ui-history-clear", "type": "image"})["cleared"]).To(Equal(1.0))
		live, _ := listIDs("ann", "video")
		Expect(live).To(Equal([]string{"v1"}))
		Expect(read("ann", map[string]any{"tool": "ui-history-clear"})["cleared"]).To(Equal(1.0))
		live, dead := listIDs("ann", "video")
		Expect(live).To(BeEmpty())
		Expect(dead).To(Equal([]string{"v1"}))
	})

	It("refuses one bad entry and saves the others", func() {
		bad := record("p2", 20)
		bad["type"] = "threed"
		out := read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{record("p1", 10), bad}})
		Expect(out["ok"]).To(BeTrue())
		Expect(out["saved"]).To(HaveLen(1))
		refused := out["refused"].([]any)
		Expect(refused).To(HaveLen(1))
		Expect(refused[0].(map[string]any)["id"]).To(Equal("p2"))
		Expect(refused[0].(map[string]any)["error"]).To(ContainSubstring("workspace"))
	})

	It("answers a mistake as a correctable refusal", func() {
		out := read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{}})
		Expect(out["ok"]).To(BeFalse())
		Expect(out["error"]).To(ContainSubstring("1 to 50"))
		many := []any{}
		for i := 0; i <= tools.MaxPut; i++ {
			many = append(many, record(fmt.Sprintf("p%d", i), int64(i)))
		}
		Expect(read("ann", map[string]any{"tool": "ui-history-put", "entries": many})["ok"]).To(BeFalse())
		extra := record("p1", 10)
		extra["version"] = 7
		Expect(read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{extra}})["ok"]).To(BeFalse())
		Expect(read("ann", map[string]any{"tool": "ui-history-list"})["ok"]).To(BeFalse())
		Expect(read("ann", map[string]any{"tool": "ui-history-list", "type": "threed"})["ok"]).To(BeFalse())
		Expect(read("ann", map[string]any{"tool": "ui-history-delete", "id": "p1"})["ok"]).To(BeFalse())
		Expect(read("ann", map[string]any{"tool": "ui-history-clear", "type": "nope"})["ok"]).To(BeFalse())
	})

	It("does not serve a tool it does not have", func() {
		_, err := rt.Read(ctx, env("ann", map[string]any{"tool": "nonsense"}))
		Expect(err).To(HaveOccurred())
		_, err = rt.Read(ctx, env("ann", map[string]any{}))
		Expect(err).To(HaveOccurred())
		_, isAct := any(rt).(contract.ActRuntime)
		Expect(isAct).To(BeFalse(), "every tool is a read of the page")
	})

	It("answers the largest list inside the payload bound of the host", func() {
		prompt := strings.Repeat("p", store.MaxEntryBytes-200)
		for i := 0; i < store.MaxList; i++ {
			id := fmt.Sprintf("%064d", i)
			e := map[string]any{"id": id, "type": "audio-transform", "createdAt": int64(1764500000000 + i), "updatedAt": int64(1764500000000 + i),
				"entry": map[string]any{"prompt": prompt, "results": []any{map[string]any{"url": "/generated-audio/" + id + ".wav"}}}}
			out := read("ann", map[string]any{"tool": "ui-history-put", "entries": []any{e}})
			Expect(out["saved"]).To(HaveLen(1))
		}
		for i := 0; i < store.MaxTombstones; i++ {
			Expect(read("ann", map[string]any{"tool": "ui-history-delete", "id": fmt.Sprintf("d%063d", i), "type": "audio-transform"})["ok"]).To(BeTrue())
		}
		res, err := rt.Read(ctx, env("ann", map[string]any{"tool": "ui-history-list", "type": "audio-transform"}))
		Expect(err).NotTo(HaveOccurred())
		out := decode(res.Payload)
		Expect(out["entries"]).To(HaveLen(store.MaxList))
		Expect(out["deleted"]).To(HaveLen(store.MaxTombstones))
		Expect(int64(len(res.Payload))).To(BeNumerically("<", contract.DefaultLimits().PayloadBytes))
	})
})
