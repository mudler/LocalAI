// SPDX-License-Identifier: MIT
package contract

import (
	"context"
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("What a tool does (feature level 21)", func() {
	const plain = `{"type":"object","properties":{"limit":{"type":"integer"}},"additionalProperties":false}`
	def := func(kind string, mod func(*ToolDefinition)) []ToolDefinition {
		d := ToolDefinition{Name: "t", Description: "Do a thing.", Kind: kind, InputSchema: json.RawMessage(plain)}
		if kind == ToolKindWrite || kind == ToolKindSchema {
			d.InputSchema = json.RawMessage(`{"type":"object","properties":{"resourceId":{"type":"string"}},"required":["resourceId"],"additionalProperties":false}`)
		}
		if mod != nil {
			mod(&d)
		}
		return []ToolDefinition{d}
	}
	check := func(kind string, mod func(*ToolDefinition)) error {
		return validateToolDefinitions(def(kind, mod), []string{"t"})
	}

	It("accepts the effects that fit the kind", func() {
		Expect(check(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{EffectSends} })).To(Succeed())
		Expect(check(ToolKindWrite, func(d *ToolDefinition) { d.Effects = []string{EffectChanges, EffectReadsOutside} })).To(Succeed())
		Expect(check(ToolKindCreate, func(d *ToolDefinition) { d.Effects = []string{EffectDeletes}; d.Idempotent = true })).To(Succeed())
		Expect(check(ToolKindRead, func(d *ToolDefinition) { d.Effects = []string{EffectReadsOwn} })).To(Succeed())
		Expect(check(ToolKindRead, func(d *ToolDefinition) { d.Effects = []string{EffectReadsOutside} })).To(Succeed())
	})

	It("refuses effects that do not fit, repeat or are unknown", func() {
		Expect(check(ToolKindRead, func(d *ToolDefinition) { d.Effects = []string{EffectSends} })).To(MatchError(ContainSubstring("a read tool cannot declare")))
		Expect(check(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{EffectReadsOwn} })).To(MatchError(ContainSubstring("only a read tool")))
		Expect(check(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{EffectReadsOutside} })).To(MatchError(ContainSubstring("at least one of")))
		Expect(check(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{EffectSends, EffectSends} })).To(MatchError(ContainSubstring("repeated")))
		Expect(check(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{"mails"} })).To(MatchError(ContainSubstring("unknown effect")))
		Expect(check(ToolKindRead, func(d *ToolDefinition) { d.Effects = []string{EffectReadsOwn, EffectReadsOutside} })).To(MatchError(ContainSubstring("not both")))
		Expect(check(ToolKindRead, func(d *ToolDefinition) { d.Idempotent = true })).To(MatchError(ContainSubstring("idempotent")))
	})

	It("checks the output fields like the fields of an event", func() {
		ok := []EventField{{Path: "id", Type: FieldText, Label: Localized{Text: "ID"}}}
		Expect(check(ToolKindCreate, func(d *ToolDefinition) { d.Effects = []string{EffectChanges}; d.Output = ok })).To(Succeed())
		bad := []EventField{{Path: "id", Type: "blob", Label: Localized{Text: "ID"}}}
		Expect(check(ToolKindCreate, func(d *ToolDefinition) { d.Output = bad })).To(MatchError(ContainSubstring("output")))
	})

	It("fails closed: a tool that acts and says nothing may send or delete, and may read outside content", func() {
		undeclared := def(ToolKindAction, nil)[0]
		Expect(undeclared.SendsOrDeletes()).To(BeTrue())
		Expect(undeclared.ReadsOutside()).To(BeTrue())
		changes := def(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{EffectChanges} })[0]
		Expect(changes.SendsOrDeletes()).To(BeFalse())
		Expect(changes.ReadsOutside()).To(BeFalse())
		deletes := def(ToolKindWrite, func(d *ToolDefinition) { d.Effects = []string{EffectChanges, EffectDeletes} })[0]
		Expect(deletes.SendsOrDeletes()).To(BeTrue())
		read := def(ToolKindRead, nil)[0]
		Expect(read.SendsOrDeletes()).To(BeFalse())
		Expect(read.ReadsOutside()).To(BeTrue())
		own := def(ToolKindRead, func(d *ToolDefinition) { d.Effects = []string{EffectReadsOwn} })[0]
		Expect(own.ReadsOutside()).To(BeFalse())
	})

	It("needs feature level 21", func() {
		m, err := ParseManifest(fixture())
		Expect(err).NotTo(HaveOccurred())
		m.Capabilities.Tools = []string{"t"}
		m.Capabilities.Actions = true
		m.Capabilities.ToolDefinitions = def(ToolKindAction, func(d *ToolDefinition) { d.Effects = []string{EffectChanges} })
		m.FeatureLevel = 20
		Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring("must declare featureLevel 21")))
		m.FeatureLevel = 21
		Expect(ValidateManifest(m, compatible())).To(Succeed())
		h := compatible()
		h.FeatureLevel = 20
		Expect(ValidateManifest(m, h)).To(MatchError("needs a newer LocalAI"))
	})

	It("carries the idempotency key of a call in the context and checks it in the envelope", func() {
		ctx := WithIdempotencyKey(context.Background(), "wf:r1:s1:0")
		Expect(IdempotencyKeyFrom(ctx)).To(Equal("wf:r1:s1:0"))
		Expect(IdempotencyKeyFrom(context.Background())).To(BeEmpty())
		Expect(ValidIdempotencyKey("")).To(BeTrue())
		Expect(ValidIdempotencyKey(strings.Repeat("k", MaxIdempotencyKey+1))).To(BeFalse())
		Expect(ValidIdempotencyKey("a\nb")).To(BeFalse())
	})
})
