package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// writeNemochonkTokenizer writes a small Hugging Face tokenizer.json in the form
// NemoChonk's own file has (the Tekken v15 split, plain byte-level BPE, ids
// 0..999 control tokens, one token per byte after them, no merges) and the model's
// chat template, into dir. It needs a Python with Strata's tokenizer imports.
const nemochonkTokenizerMaker = `
import json, sys
root, out, template = sys.argv[1:4]
sys.path.insert(0, root + "/tools")
import strata_tokenizer as st
names = {0: "<unk>", 1: "<s>", 2: "</s>", 3: "[INST]", 4: "[/INST]", 5: "[AVAILABLE_TOOLS]", 6: "[/AVAILABLE_TOOLS]",
         7: "[TOOL_RESULTS]", 8: "[/TOOL_RESULTS]", 9: "[TOOL_CALLS]", 10: "[IMG]", 11: "<pad>", 12: "[IMG_BREAK]",
         13: "[IMG_END]", 17: "[SYSTEM_PROMPT]", 18: "[/SYSTEM_PROMPT]", 32: "[ARGS]", 33: "[CALL_ID]", 34: "[THINK]",
         35: "[/THINK]", 36: "[MODEL_SETTINGS]", 37: "[/MODEL_SETTINGS]"}
added = [{"id": i, "content": names.get(i, "<SPECIAL_%d>" % i), "special": True} for i in range(1000)]
vocab = {st.BYTE_TO_UNICODE[b]: 1000 + b for b in range(256)}
tok = {"pre_tokenizer": {"type": "Sequence", "pretokenizers": [
           {"type": "Split", "pattern": {"Regex": st.NEMOCHONK_PATTERN}, "behavior": "Isolated", "invert": False},
           {"type": "ByteLevel", "add_prefix_space": False, "use_regex": False}]},
       "model": {"type": "BPE", "vocab": vocab, "merges": [], "byte_fallback": False, "ignore_merges": False},
       "added_tokens": added, "normalizer": None}
open(out + "/tokenizer.json", "w", encoding="utf-8").write(json.dumps(tok))
open(out + "/chat_template.jinja", "w", encoding="utf-8", newline="\n").write(open(template, encoding="utf-8").read())
`

// The NemoChonk tokenizer helper, against a real Strata checkout (STRATA_ROOT), a
// Python with regex and jinja2 (STRATA_TEST_PYTHON, default python3) and the model's
// chat_template.jinja (STRATA_TEST_NEMOCHONK_TEMPLATE, terminal/data/nemochonk-chat_template.jinja
// of Strata): skipped otherwise. The tokenizer is a synthetic one with the real layout,
// not the model's (which is 22 MB); ids of the control tokens are the model's.
var _ = Describe("nemochonk helper", func() {
	It("renders the prompt, widens the picture placeholders and parses the reply", func() {
		root, python, tpl := os.Getenv("STRATA_ROOT"), os.Getenv("STRATA_TEST_PYTHON"), os.Getenv("STRATA_TEST_NEMOCHONK_TEMPLATE")
		if root == "" || tpl == "" {
			Skip("set STRATA_ROOT and STRATA_TEST_NEMOCHONK_TEMPLATE to run")
		}
		if python == "" {
			python = "python3"
		}
		dir := GinkgoT().TempDir()
		out, err := exec.Command(python, "-I", "-c", nemochonkTokenizerMaker, root, dir, tpl).CombinedOutput() // #nosec G204 -- test input
		Expect(err).ToNot(HaveOccurred(), string(out))

		tok, err := newHelperTokenizer(python, root, dir, familyNemochonk, time.Minute)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = tok.Close() }()
		eos, ok := tok.EOSID()
		Expect(ok).To(BeTrue())
		Expect(eos).To(Equal(2))

		// A plain turn: <s>, the settings block with the default effort, [INST]..[/INST].
		pr, err := tok.Prompt(promptRequest{Messages: []map[string]any{{"role": "user", "content": "hi"}}})
		Expect(err).ToNot(HaveOccurred())
		Expect(pr.Thinking).To(BeTrue())
		Expect(pr.IDs).To(ContainElements(1, 3, 4, 36, 37))
		text := ""
		for _, id := range pr.IDs {
			b, _ := tok.TokenBytes(id)
			text += string(b)
		}
		Expect(text).To(ContainSubstring(`[MODEL_SETTINGS]{"reasoning_effort": "high"}[/MODEL_SETTINGS]`))

		// Reasoning off: no settings block, and the empty thinking block closes the prompt.
		pr, err = tok.Prompt(promptRequest{Messages: []map[string]any{{"role": "user", "content": "hi"}}, ReasoningEffort: "none"})
		Expect(err).ToNot(HaveOccurred())
		Expect(pr.Thinking).To(BeFalse())
		Expect(pr.IDs).ToNot(ContainElement(36))
		Expect(pr.IDs[len(pr.IDs)-2:]).To(Equal([]int{34, 35}))

		// A forced tool call turns thinking off and opens the call in NemoChonk's spelling.
		tools := []any{map[string]any{"type": "function", "function": map[string]any{
			"name": "get_weather", "description": "weather",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
		}}}
		pr, err = tok.Prompt(promptRequest{Messages: []map[string]any{{"role": "user", "content": "hi"}}, Tools: tools, ToolChoice: "required"})
		Expect(err).ToNot(HaveOccurred())
		Expect(pr.Thinking).To(BeFalse())
		Expect(pr.Force).To(Equal("[TOOL_CALLS]get_weather[ARGS]"))

		// A picture part: one [IMG] in the prompt, widened to the grid of the file (a 2x2 picture is one cell).
		img, err := base64.StdEncoding.DecodeString(tinyPNG())
		Expect(err).ToNot(HaveOccurred())
		file := filepath.Join(GinkgoT().TempDir(), "p.png")
		Expect(os.WriteFile(file, img, 0o600)).To(Succeed())
		ids, err := tok.ExpandImages([]int{1, 3, 10, 5, 4}, []string{file})
		Expect(err).ToNot(HaveOccurred())
		Expect(ids).To(Equal([]int{1, 3, 10, 13, 5, 4}))
		_, err = tok.ExpandImages([]int{1, 5}, []string{file})
		Expect(err).To(MatchError(ContainSubstring("do not match")))

		// The reply: reasoning, text and a call.
		pa, _, err := tok.NewParser(true, flattenTools(tools), "")
		Expect(err).ToNot(HaveOccurred())
		defer pa.Close()
		reply := `[THINK]plan[/THINK]Ok.[TOOL_CALLS]get_weather[ARGS]{"city": "Rome"}`
		var evs []parseEvent
		for i := 0; i < len(reply); i += 7 {
			e, err := pa.Feed(reply[i:min(i+7, len(reply))])
			Expect(err).ToNot(HaveOccurred())
			evs = append(evs, e...)
		}
		e, err := pa.Finish("stop")
		Expect(err).ToNot(HaveOccurred())
		evs = append(evs, e...)
		var reasoning, content string
		var final *parseCall
		for _, ev := range evs {
			switch ev.Kind {
			case "reasoning":
				reasoning += ev.Text
			case "content":
				content += ev.Text
			case "tool_call":
				final = ev.Call
			}
		}
		Expect(reasoning).To(ContainSubstring("plan"))
		Expect(strings.TrimSpace(content)).To(Equal("Ok."))
		Expect(final).ToNot(BeNil())
		Expect(final.Name).To(Equal("get_weather"))
		Expect(string(final.Arguments)).To(ContainSubstring("Rome"))
	})
})
