// SPDX-License-Identifier: MIT

// Package eventconformance is the test every add-on that declares events must
// pass. It reads the manifest and checks the declarations (fields with
// examples, samples that validate, labels in every language the add-on
// ships), the payloads the add-on emits, and the behaviour of the /events
// route: the first poll returns no events, an unchanged source keeps its
// cursor, dedupe keys are stable and describe answers within the contract.
//
// An add-on author calls Register from a Ginkgo suite with the manifest and a
// function that builds the hooks into the add-on (its runtime, or a client of
// a test instance). A declaration that passes works with the host's start, condition and picker code with no change
// to the host.
package eventconformance

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Subject is an add-on under test.
type Subject struct {
	// Events serves the /events route. It is needed when the add-on
	// declares a watched event or one that describes.
	Events contract.EventsRuntime
	// Emitted makes the add-on emit events of an emitted type, such as by
	// running the tool that changes a thing, and returns the payloads it sent.
	// Nil skips the check of emitted payloads.
	Emitted func(ctx context.Context, typ string) ([]json.RawMessage, error)
	// Change changes the source of a watched type, so that the next poll
	// finds at least one event. Nil skips the checks that need a change.
	Change func(ctx context.Context, typ string) error
	// Setup is the setup of the requests of each type, by type.
	Setup map[string]map[string]string
	// Binding is the binding of the requests of each type, by type.
	Binding map[string]string
	// Timeout bounds each call. Zero is contract.EventsTimeout.
	Timeout time.Duration
}

// Register declares the specs of the suite. Call it where Ginkgo specs are
// declared. The manifest is the manifest.json of the add-on: it is read while
// the specs are built, one group per declared event. newSubject runs before
// each spec, inside it, so it may use GinkgoT().TempDir and DeferCleanup.
func Register(manifest []byte, newSubject func() Subject) {
	m, err := contract.ParseManifest(manifest)
	const title = "event conformance"
	if err != nil || len(m.Capabilities.Events) == 0 {
		It(title+" has a manifest that declares events", func() {
			Expect(err).NotTo(HaveOccurred(), "the manifest does not parse")
			Expect(m.Capabilities.Events).NotTo(BeEmpty(), "the manifest declares no events")
		})
		return
	}
	langs := shippedLanguages(m)
	Context(title+" of "+m.ID, func() {
		var (
			s       Subject
			timeout time.Duration
		)
		BeforeEach(func() {
			s = newSubject()
			timeout = s.Timeout
			if timeout <= 0 {
				timeout = contract.EventsTimeout
			}
		})
		for _, d := range m.Capabilities.Events {
			Context(d.Type, func() {
				It("declares fields with examples", func() { checkFields(d) })
				It("labels every shipped language", func() { checkLabels(d, langs) })
				It("its sample validates", func() {
					p, err := contract.SamplePayload(d)
					Expect(err).NotTo(HaveOccurred())
					Expect(contract.ValidateEventPayload(d, p)).To(Succeed(), "the sample built from the examples is refused")
				})
				if d.Detection() == contract.DetectEmit {
					It("emits payloads that match the declaration", func() {
						if s.Emitted == nil {
							Skip("the subject has no Emitted")
						}
						ctx, cancel := context.WithTimeout(context.Background(), timeout)
						defer cancel()
						ps, err := s.Emitted(ctx, d.Type)
						Expect(err).NotTo(HaveOccurred())
						Expect(ps).NotTo(BeEmpty(), "the add-on emitted nothing")
						for _, p := range ps {
							Expect(contract.ValidateEventPayload(d, p)).To(Succeed(), "an emitted payload is refused")
						}
					})
				}
				if d.Detection() == contract.DetectWatch || d.Describes() {
					It("has the /events route it needs", func() {
						Expect(s.Events).NotTo(BeNil(), "the event needs the /events route, and the subject has no Events")
					})
				}
				if d.Describes() {
					It("describes within the contract", func() { checkDescribe(s, d, timeout) })
				}
				if d.Detection() == contract.DetectWatch {
					It("polls without a backlog, with a stable cursor and stable dedupe keys", func() { checkPoll(s, d, timeout) })
				}
			})
		}
	})
}

func checkFields(d contract.EventDeclaration) {
	GinkgoHelper()
	Expect(d.Fields).NotTo(BeEmpty(), "the declaration has no fields: declare the typed fields of the payload")
	var problems []string
	for _, f := range d.Fields {
		if len(f.Example) == 0 {
			problems = append(problems, fmt.Sprintf("field %s has no example", f.Path))
		}
		if f.Description == nil {
			problems = append(problems, fmt.Sprintf("field %s has no description", f.Path))
		}
	}
	Expect(strings.Join(problems, "\n")).To(BeEmpty())
}

// shippedLanguages are the languages the add-on translates its title or its
// text to, apart from English.
func shippedLanguages(m contract.Manifest) []string {
	var out []string
	add := func(tags ...string) {
		for _, tag := range tags {
			if tag != "en" && !slices.Contains(out, tag) {
				out = append(out, tag)
			}
		}
	}
	if u := m.Capabilities.UI; u != nil {
		if u.Title != nil {
			add(u.Title.Languages()...)
		}
		if u.Description != nil {
			add(u.Description.Languages()...)
		}
	}
	for tag := range m.I18n {
		add(tag)
	}
	slices.Sort(out)
	return out
}

func checkLabels(d contract.EventDeclaration, langs []string) {
	GinkgoHelper()
	var problems []string
	check := func(what string, l contract.Localized) {
		for _, tag := range langs {
			if l.ByLanguage == nil || l.ByLanguage[tag] == "" {
				problems = append(problems, fmt.Sprintf("%s has no %s text", what, tag))
			}
		}
	}
	check("the label", d.Label)
	var walk func(prefix string, fs []contract.EventField)
	walk = func(prefix string, fs []contract.EventField) {
		for _, f := range fs {
			check("field "+prefix+f.Path, f.Label)
			if f.Description != nil {
				check("the description of field "+prefix+f.Path, *f.Description)
			}
			walk(prefix+f.Path+".", f.Fields)
		}
	}
	walk("", d.Fields)
	for _, s := range d.Setup {
		check("setup "+s.Name, s.Label)
		for _, c := range s.Choices {
			check("choice "+c.ID+" of setup "+s.Name, c.Label)
		}
	}
	Expect(strings.Join(problems, "\n")).To(BeEmpty())
}

func request(s Subject, d contract.EventDeclaration, op, cursor string) contract.EventsRequest {
	return contract.EventsRequest{Op: op, Type: d.Type, Cursor: cursor, Setup: s.Setup[d.Type], Binding: s.Binding[d.Type]}
}

func call(s Subject, d contract.EventDeclaration, req contract.EventsRequest, timeout time.Duration) contract.EventsResponse {
	GinkgoHelper()
	Expect(s.Events).NotTo(BeNil(), "the event needs the /events route, and the subject has no Events")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	r, err := s.Events.Events(ctx, req)
	Expect(err).NotTo(HaveOccurred(), "%s", req.Op)
	Expect(r.Validate(req, d)).To(Succeed(), "%s: the answer breaks the contract", req.Op)
	return r
}

func checkDescribe(s Subject, d contract.EventDeclaration, timeout time.Duration) {
	GinkgoHelper()
	r := call(s, d, request(s, d, contract.EventsDescribeOp, ""), timeout)
	if d.DynamicFields && len(r.Fields) == 0 {
		GinkgoWriter.Println("describe returned no dynamic fields")
	}
	for _, st := range d.Setup {
		if st.From == contract.SetupFromDescribe && !st.Optional {
			Expect(r.Choices[st.Name]).NotTo(BeEmpty(), "describe returned no values for setup %s", st.Name)
		}
	}
}

func checkPoll(s Subject, d contract.EventDeclaration, timeout time.Duration) {
	GinkgoHelper()
	first := call(s, d, request(s, d, contract.EventsPollOp, ""), timeout)
	Expect(first.Events).To(BeEmpty(), "the first poll returned events: it must return the current cursor only")
	again := call(s, d, request(s, d, contract.EventsPollOp, first.Cursor), timeout)
	Expect(again.Events).To(BeEmpty(), "an unchanged source returned events")
	Expect(again.Cursor).To(Equal(first.Cursor), "an unchanged source moved the cursor")
	if s.Change == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	Expect(s.Change(ctx, d.Type)).To(Succeed(), "change")
	next := call(s, d, request(s, d, contract.EventsPollOp, first.Cursor), timeout)
	Expect(next.Events).NotTo(BeEmpty(), "a poll after a change returned no events")
	Expect(next.Cursor).NotTo(Equal(first.Cursor), "a poll that returned events kept the old cursor")
	repeat := call(s, d, request(s, d, contract.EventsPollOp, first.Cursor), timeout)
	Expect(repeat.Events).To(HaveLen(len(next.Events)), "the same poll returned another number of events")
	for i := range next.Events {
		Expect(repeat.Events[i].DedupeKey).To(Equal(next.Events[i].DedupeKey), "event %d: the dedupe key changed", i)
	}
	after := call(s, d, request(s, d, contract.EventsPollOp, next.Cursor), timeout)
	Expect(after.Events).To(BeEmpty(), "a poll from the new cursor returned events again")
}
