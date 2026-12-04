//go:build !windows

// SPDX-License-Identifier: MIT
package access_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/tests/addons/foundation/cluster"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The two installed add-ons and one that is not installed. Every name an
// add-on declares (tools, skill, event type, connector kind, search source,
// titles) contains its ID, so "no trace of b" is a plain text search of an
// answer.
const (
	alpha   = "acc-alpha"
	beta    = "acc-beta"
	unknown = "acc-gamma"
)

// accessPackage is a fixture add-on that declares a tool, a skill, an event a
// watch and an automation can take, and a connector kind.
func accessPackage(id string) cluster.Package {
	tool := func(name, description string) map[string]any {
		return map[string]any{"name": name, "description": description + " (" + id + ")", "kind": "read",
			"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"q": map[string]any{"type": "string", "description": "What to look for."}}}}
	}
	return cluster.Package{
		ID: id, Version: "1.0.0", FeatureLevel: 19,
		Capabilities: map[string]any{
			"service":         true,
			"tools":           []string{"search", "lookup"},
			"toolDefinitions": []any{tool("search", "Search the models of "+id+"."), tool("lookup", "Look up one item of "+id+".")},
			"hostOperations":  map[string]any{"optional": []string{"events.emit"}},
			"events": []any{map[string]any{"type": id + ".item.created", "lifecycle": "created", "key": "item.id", "title": "item.title",
				"label": map[string]string{"en": "An item of " + id + " is added"}}},
			"connector": map[string]any{"kinds": []any{map[string]any{"id": id, "title": id + " chat", "description": "Talk to an agent through " + id + ".",
				"senderHint": "an " + id + " user", "delivery": "pull", "toolOnly": true}}},
			"skillDefinitions": []any{map[string]any{"name": id}},
		},
		Files: map[string]string{"skills/" + id + "/SKILL.md": "---\nname: " + id + "\ndescription: How to use " + id + ".\n---\nUse the tools of " + id + ".\n"},
	}
}

// notesPackage is a fixture add-on that serves the memory and the model-search
// provider slots. It is apart from accessPackage because the skills and the
// tools of an add-on that declares a provider slot count only while a person
// picked it.
func notesPackage(id string) cluster.Package {
	empty := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}
	return cluster.Package{
		ID: id, Version: "1.0.0", FeatureLevel: 19,
		Capabilities: map[string]any{
			"service": true,
			"tools":   []string{"recall", "search"},
			"toolDefinitions": []any{
				map[string]any{"name": "recall", "description": "Recall the notes kept by " + id + ".", "kind": "read", "inputSchema": empty},
				map[string]any{"name": "search", "description": "Search the models of " + id + ".", "kind": "read", "inputSchema": empty}},
			"provides": []any{map[string]any{"slot": "memory", "slotVersion": 1, "roles": map[string]any{"read": []string{"recall"}}},
				map[string]any{"slot": "model-search", "slotVersion": 1, "roles": map[string]any{"search": "search"}}},
			"modelSearch": map[string]any{"source": map[string]any{"id": id, "title": id + " models", "icon": "cloud"}, "sorts": []string{"downloads"}},
		},
	}
}

var seq atomic.Int64

func nextID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano()%1_000_000, seq.Add(1))
}

func do(cl cluster.Client, method, path string, body any) *cluster.Response {
	GinkgoHelper()
	r, err := cl.Do(method, path, body, nil)
	Expect(err).NotTo(HaveOccurred())
	return r
}

func okJSON(cl cluster.Client, method, path string, body any, status int) map[string]any {
	GinkgoHelper()
	r := do(cl, method, path, body)
	Expect(r.Status).To(Equal(status), "%s %s: %s", method, path, r.String())
	out := map[string]any{}
	Expect(r.JSON(&out)).To(Succeed(), r.String())
	return out
}

func dispatch(cl cluster.Client, request map[string]any) *cluster.Response {
	GinkgoHelper()
	if _, ok := request["operationId"]; !ok {
		request["operationId"] = nextID("op")
	}
	if _, ok := request["arguments"]; !ok {
		request["arguments"] = map[string]any{}
	}
	return do(cl, "POST", "/api/addons/dispatch", request)
}

// volatile are the parts of a reply that differ between two requests and are
// not about the add-on: operation IDs, record IDs and times.
var volatile = []*regexp.Regexp{
	regexp.MustCompile(`op-\d+-\d+`),
	regexp.MustCompile(`"(id|trigger_id|workflow_id)":"[^"]*"`),
	regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`),
}

func normalized(r *cluster.Response, id string) string {
	s := strings.ReplaceAll(r.String(), id, "<addon>")
	for _, re := range volatile {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if k, _, ok := strings.Cut(m, ":"); ok && strings.HasPrefix(m, `"`) {
				return k + `:"<id>"`
			}
			return "<volatile>"
		})
	}
	return s
}

// sameAnswer asks the same thing about b and about an add-on that is not
// installed, and requires the two answers to be equal once the IDs are
// swapped: a refusal tells nothing that an unknown add-on does not.
func sameAnswer(what string, ask func(id string) *cluster.Response) *cluster.Response {
	GinkgoHelper()
	refused, missing := ask(beta), ask(unknown)
	Expect(refused.Status).To(Equal(missing.Status), "%s: %s vs %s", what, refused.String(), missing.String())
	Expect(normalized(refused, beta)).To(Equal(normalized(missing, unknown)), "%s:\n%s\nvs\n%s", what, refused.String(), missing.String())
	return refused
}

// sameAsUnknown is sameAnswer for a request that is refused.
func sameAsUnknown(what string, ask func(id string) *cluster.Response) {
	GinkgoHelper()
	r := sameAnswer(what, ask)
	Expect(r.Status).To(BeNumerically(">=", 400), "%s: %s", what, r.String())
}

// listings are the answers that list add-ons or what they declare, each
// read as the person reads it.
//
// ownerOnly marks a listing that a frontend of this cluster cannot fill for
// anyone, the administrator included: the watch sources and the automation
// catalog read the add-on manager of the process, which only the owner runs,
// and the add-on skill files are in the owner's file storage, which the nodes
// of the harness do not share. On a frontend such a listing is only checked
// for what it must not show.
var listings = []struct {
	name, path string
	ownerOnly  bool
}{
	{"apps", "/api/addons/apps", false},
	{"chat tool list", "/api/chats/draft/addons?model=mock-model", false},
	{"provider slots", "/api/chats/providers", false},
	{"watch sources", "/api/chats/triggers/sources", true},
	{"connector kinds", "/api/chats/connectors/kinds", false},
	{"skills", "/api/chats/skills", true},
	{"automation catalog", "/api/chats/automations/catalog", true},
}

// offered is what a /v1/chat/completions request with add-on tools on offers
// the model: the scripted model answers with the names of the tools it got.
func offered(cl cluster.Client, ids string) (int, []string) {
	GinkgoHelper()
	metadata := map[string]string{"addon_tools": "true"}
	if ids != "" {
		metadata["addon_tool_ids"] = ids
	}
	r := do(cl, "POST", "/v1/chat/completions", map[string]any{
		"model": "mock-model", "metadata": metadata,
		"messages": []any{map[string]any{"role": "user", "content": "ECHO_TOOL_NAMES"}},
	})
	if r.Status != 200 {
		return r.Status, nil
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	Expect(r.JSON(&out)).To(Succeed(), r.String())
	Expect(out.Choices).NotTo(BeEmpty(), r.String())
	text := out.Choices[0].Message.Content
	Expect(text).To(HavePrefix("TOOL_NAMES="), r.String())
	var names []string
	for _, n := range strings.Split(strings.TrimPrefix(text, "TOOL_NAMES="), ",") {
		if n != "" {
			names = append(names, n)
		}
	}
	return 200, names
}

// chatTurn is one server-side chat turn of a person on the mock model.
type chatTurn struct {
	// tool is the text of the tool message, empty when no tool ran.
	tool string
	// reply is the last text of the assistant.
	reply string
	// failure is the error the chat reports, if any.
	failure string
}

// newChat creates a chat on the mock model, with a saved agent when agent is
// set.
func newChat(cl cluster.Client, agent string) string {
	GinkgoHelper()
	body := map[string]any{"model": "mock-model"}
	if agent != "" {
		body["agent_id"] = agent
	}
	out := okJSON(cl, "POST", "/api/chats", body, 201)
	id, _ := out["id"].(string)
	Expect(id).NotTo(BeEmpty())
	return id
}

// callTool scripts one call of an add-on tool in a chat and waits for the
// turn to end: the scripted model answers its first turn with the call.
func callTool(cl cluster.Client, chat, addon, tool string) chatTurn {
	GinkgoHelper()
	raw, err := json.Marshal(map[string]any{"q": "x"})
	Expect(err).NotTo(HaveOccurred())
	text := "Please run ADDON_TOOL_CALL:addon__" + addon + "__" + tool + ":" + base64.RawURLEncoding.EncodeToString(raw)
	r := do(cl, "POST", "/api/chats/"+chat+"/messages", map[string]string{"text": text})
	Expect(r.Status).To(Equal(200), r.String())
	var turn chatTurn
	Eventually(func() bool {
		info := okJSON(cl, "GET", "/api/chats/"+chat, nil, 200)
		if running, _ := info["running"].(bool); running {
			return false
		}
		turn = chatTurn{}
		if e, ok := info["error"].(string); ok {
			turn.failure = e
		}
		msgs, _ := okJSON(cl, "GET", "/api/chats/"+chat+"/messages?after=0", nil, 200)["messages"].([]any)
		for _, m := range msgs {
			mm, _ := m.(map[string]any)
			switch mm["role"] {
			case "tool":
				turn.tool, _ = mm["text"].(string)
			case "assistant":
				if t, _ := mm["text"].(string); t != "" {
					turn.reply = t
				}
			}
		}
		return turn.reply != "" || turn.failure != ""
	}, 120*time.Second, 300*time.Millisecond).Should(BeTrue(), "the turn of chat %s did not end", chat)
	return turn
}

// world is the cluster with the two add-ons running and the people set up.
type world struct {
	c *cluster.Cluster
}

func (w world) token(node, user string) cluster.Client { return w.c.Token(node, user) }

func (w world) userID(name string) string { return w.c.Creds.Users[name].ID }

// setAddons is the administrator's save of one person's add-on list.
func (w world) setAddons(name string, only bool, ids ...string) {
	GinkgoHelper()
	body := map[string]any{"enabled": only, "addons": ids}
	// Saved on a frontend, which runs no add-on manager: a move from every
	// add-on to a list still takes the others away, with no warning.
	out := okJSON(w.token(cluster.FrontA, "admin"), "PUT", "/api/auth/admin/users/"+w.userID(name)+"/addons", body, 200)
	Expect(out).NotTo(HaveKey("warning"))
}

// grant gives a person the features of chats with agents, automations and
// connectors; addons adds the add-on feature.
func (w world) grant(name string, addons bool) {
	GinkgoHelper()
	perms := map[string]bool{"agents": true, "triggers": true, "connectors": true, "addons": addons}
	okJSON(w.token(cluster.FrontA, "admin"), "PUT", "/api/auth/admin/users/"+w.userID(name)+"/permissions", perms, 200)
}

func lifecycle(cl cluster.Client, id, action string, generation uint64, version string) {
	GinkgoHelper()
	args := map[string]any{}
	if version != "" {
		args = map[string]any{"sourceId": "fixture", "version": version}
	}
	r := dispatch(cl, map[string]any{"addonId": id, "action": action, "generation": generation, "arguments": args})
	Expect(r.Status).To(Equal(200), "%s %s: %s", action, id, r.String())
}

func serve() world {
	GinkgoHelper()
	c := start(accessPackage(alpha), accessPackage(beta), notesPackage(alpha+"-notes"), notesPackage(beta+"-notes"))
	w := world{c: c}
	admin := w.token(cluster.FrontA, "admin")
	for _, id := range []string{alpha, beta, alpha + "-notes", beta + "-notes"} {
		lifecycle(admin, id, "install", 0, "1.0.0")
		lifecycle(admin, id, "enable", 1, "")
	}
	Eventually(func() int {
		var out struct {
			Apps []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"apps"`
		}
		r := do(admin, "GET", "/api/addons/apps", nil)
		if r.Status != 200 || r.JSON(&out) != nil {
			return 0
		}
		n := 0
		for _, a := range out.Apps {
			if a.State == "running" {
				n++
			}
		}
		return n
	}, 60*time.Second, 200*time.Millisecond).Should(Equal(4), "every add-on running")
	for _, name := range []string{"member", "friend", "viewer", "editor"} {
		w.grant(name, true)
	}
	w.grant("outsider", false)
	w.setAddons("member", true, alpha, alpha+"-notes")
	w.setAddons("friend", true)
	return w
}

// nodes are the instances a spec asks: the owner and a frontend that forwards
// every add-on call to it.
var nodes = []string{cluster.Owner, cluster.FrontA}

var _ = Describe("per-user add-on access", Ordered, ContinueOnFailure, func() {
	var w world

	BeforeAll(func() { w = serve() })

	// A failed spec shows the end of each server's log.
	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			for _, n := range nodes {
				_, _ = fmt.Fprintf(GinkgoWriter, "---- %s log\n%s\n", n, w.c.Nodes[n].Tail(2000))
			}
		}
	})

	// Each listing is asked of each person on each node. A finding names the
	// node, the person and the listing, and all are reported at once.
	listingFindings := func(who string, wantAlpha, wantBeta bool) []string {
		var out []string
		for _, n := range nodes {
			for _, l := range listings {
				r := do(w.token(n, who), "GET", l.path, nil)
				if l.ownerOnly && n != cluster.Owner {
					if (!wantAlpha && strings.Contains(r.String(), alpha)) || (!wantBeta && strings.Contains(r.String(), beta)) {
						out = append(out, fmt.Sprintf("%s %s %s: lists a refused add-on: %s", n, who, l.name, r.String()))
					}
					continue
				}
				switch {
				case r.Status != 200:
					out = append(out, fmt.Sprintf("%s %s %s: status %d %s", n, who, l.name, r.Status, r.String()))
				case strings.Contains(r.String(), alpha) != wantAlpha:
					out = append(out, fmt.Sprintf("%s %s %s: a listed=%v, want %v", n, who, l.name, !wantAlpha, wantAlpha))
				case strings.Contains(r.String(), beta) != wantBeta:
					out = append(out, fmt.Sprintf("%s %s %s: b listed=%v, want %v", n, who, l.name, !wantBeta, wantBeta))
				}
			}
		}
		return out
	}

	It("shows a person on Only [a] no trace of b in any listing, on the owner and on a frontend", func() {
		Expect(strings.Join(listingFindings("member", true, false), "\n")).To(BeEmpty())
	})

	It("shows a person on Only [] none and the administrator and a person on All both", func() {
		var all []string
		all = append(all, listingFindings("admin", true, true)...)
		all = append(all, listingFindings("viewer", true, true)...)
		all = append(all, listingFindings("friend", false, false)...)
		Expect(strings.Join(all, "\n")).To(BeEmpty())
	})

	It("keeps model search an administrator's surface: the administrator sees both sources, a person neither", func() {
		for _, n := range nodes {
			r := do(w.token(n, "admin"), "GET", "/api/models/search/sources", nil)
			Expect(r.Status).To(Equal(200), "%s: %s", n, r.String())
			Expect(r.String()).To(And(ContainSubstring(alpha+"-notes"), ContainSubstring(beta+"-notes")), n)
			for _, who := range []string{"member", "friend"} {
				for _, path := range []string{"/api/models/search/sources", "/api/models/search?q=x"} {
					r := do(w.token(n, who), "GET", path, nil)
					Expect(r.Status).To(Equal(403), "%s %s %s: %s", n, who, path, r.String())
					Expect(r.String()).NotTo(Or(ContainSubstring(alpha), ContainSubstring(beta)), n)
				}
			}
		}
	})

	It("offers the tools of b to no /v1/chat/completions request of a person who may not use b", func() {
		for _, n := range nodes {
			status, names := offered(w.token(n, "member"), "")
			Expect(status).To(Equal(200), n)
			Expect(names).To(ContainElement("addon__"+alpha+"__lookup"), n)
			Expect(strings.Join(names, ",")).NotTo(ContainSubstring(beta), n)

			status, names = offered(w.token(n, "friend"), "")
			Expect(status).To(Equal(200), n)
			Expect(names).To(BeEmpty(), n)

			status, names = offered(w.token(n, "admin"), "")
			Expect(status).To(Equal(200), n)
			Expect(names).To(ContainElements("addon__"+alpha+"__lookup", "addon__"+beta+"__lookup"), n)

			// Naming b gives what naming an add-on that is not installed gives.
			sb, nb := offered(w.token(n, "member"), beta)
			su, nu := offered(w.token(n, "member"), unknown)
			Expect(sb).To(Equal(su), n)
			Expect(nb).To(Equal(nu), n)
			Expect(nb).To(BeEmpty(), n)
		}
	})

	It("answers a direct request about b as one about an add-on that is not installed", func() {
		for _, n := range nodes {
			member := w.token(n, "member")
			sameAsUnknown(n+" dispatch", func(id string) *cluster.Response {
				return dispatch(member, map[string]any{"addonId": id, "action": "read", "generation": 1, "arguments": map[string]any{"tool": "lookup"}})
			})
			sameAsUnknown(n+" icon", func(id string) *cluster.Response { return do(member, "GET", "/api/addons/apps/"+id+"/icon", nil) })
			sameAsUnknown(n+" user settings", func(id string) *cluster.Response {
				return do(member, "GET", "/api/addons/"+id+"/user-settings", nil)
			})
			sameAsUnknown(n+" add-on skill", func(id string) *cluster.Response {
				return do(member, "GET", "/api/chats/skills/addon/"+id+"?addon="+id, nil)
			})
			sameAsUnknown(n+" event describe", func(id string) *cluster.Response {
				return do(member, "POST", "/api/chats/automations/catalog/describe", map[string]any{"addon": id, "type": id + ".item.created"})
			})
			sameAsUnknown(n+" watch", func(id string) *cluster.Response {
				return do(member, "POST", "/api/chats/triggers", map[string]any{"name": "Watch " + id, "prompt": "Tell me.", "kind": "reminder",
					"source": id, "event_type": id + ".item.created", "model": "mock-model", "enabled": true})
			})
			sameAsUnknown(n+" connector", func(id string) *cluster.Response {
				return do(member, "POST", "/api/chats/connectors", map[string]any{"kind": id, "name": "Mine", "token": "t-1", "enabled": false})
			})
			// The administrator reaches b.
			r := dispatch(w.token(n, "admin"), map[string]any{"addonId": beta, "action": "read", "generation": 1, "arguments": map[string]any{"tool": "lookup"}})
			Expect(r.Status).To(Equal(200), "%s: %s", n, r.String())
		}
	})

	It("checks a workflow step on b as one on an add-on that is not installed", func() {
		for _, n := range nodes {
			member := w.token(n, "member")
			checkAs := func(cl cluster.Client, id string) *cluster.Response {
				return do(cl, "POST", "/api/chats/workflows/check", map[string]any{"name": "Look", "steps": []any{
					map[string]any{"id": "a", "kind": "addon", "config_version": 1, "config": map[string]any{"addon": id, "tool": "lookup"}},
					map[string]any{"id": "n", "kind": "inbox", "config_version": 1, "config": map[string]any{"title": "Done"}},
				}, "links": []any{map[string]any{"from": "a", "to": "n"}}})
			}
			check := func(id string) *cluster.Response { return checkAs(member, id) }
			if n == cluster.Owner {
				// A frontend checks a step against the add-on catalog of its
				// own process, which only the owner runs, so there every
				// add-on step is unknown, the administrator's too.
				Expect(checkAs(w.token(n, "admin"), beta).String()).NotTo(ContainSubstring("addon.unknown_tool"), "%s: the administrator's step on b", n)
				Expect(check(alpha).String()).NotTo(ContainSubstring("addon.unknown_tool"), n)
			}
			refused, missing := check(beta), check(unknown)
			Expect(refused.Status).To(Equal(200), refused.String())
			Expect(strings.ReplaceAll(refused.String(), beta, "<addon>")).To(Equal(strings.ReplaceAll(missing.String(), unknown, "<addon>")), n)
			Expect(refused.String()).To(ContainSubstring("addon.unknown_tool"), n)
		}
	})

	It("does not let a chat of a person on Only [a] call b, and the turn ends cleanly", func() {
		for _, n := range nodes {
			member := w.token(n, "member")
			ok := callTool(member, newChat(member, ""), alpha, "lookup")
			Expect(ok.failure).To(BeEmpty(), n)
			Expect(ok.tool).To(ContainSubstring(w.userID("member")), "%s: the call of a ran as the person", n)
			refused := callTool(member, newChat(member, ""), beta, "lookup")
			missing := callTool(member, newChat(member, ""), unknown, "lookup")
			Expect(refused.failure).To(BeEmpty(), n)
			Expect(refused.tool).To(BeEmpty(), "%s: b ran in a chat of a person on Only [a]", n)
			Expect(strings.ReplaceAll(refused.reply, beta, "<addon>")).To(Equal(strings.ReplaceAll(missing.reply, unknown, "<addon>")), n)
		}
	})

	It("runs a saved agent that names an add-on that is now refused, without it and without an error", func() {
		editor := w.token(cluster.Owner, "editor")
		agent := okJSON(editor, "POST", "/api/chats/agents", map[string]any{"name": "Both", "instructions": "Help.", "model": "mock-model", "addons": []string{alpha, beta}}, 201)
		id, _ := agent["id"].(string)
		Expect(id).NotTo(BeEmpty(), "%v", agent)
		before := callTool(editor, newChat(editor, id), beta, "lookup")
		Expect(before.tool).To(ContainSubstring(w.userID("editor")), "b works while the person may use it")

		w.setAddons("editor", true, alpha)
		DeferCleanup(func() { w.setAddons("editor", false) })
		for _, n := range nodes {
			cl := w.token(n, "editor")
			draft := do(cl, "GET", "/api/chats/draft/addons?model=mock-model&agent_id="+id, nil)
			Expect(draft.Status).To(Equal(200), draft.String())
			Expect(draft.String()).NotTo(ContainSubstring(beta), n)
			Expect(draft.String()).To(ContainSubstring(alpha), n)
			chat := newChat(cl, id)
			refused := callTool(cl, chat, beta, "lookup")
			Expect(refused.failure).To(BeEmpty(), n)
			Expect(refused.tool).To(BeEmpty(), "%s: the agent called b", n)
			Expect(refused.reply).NotTo(BeEmpty(), n)
			// The same chat goes on with a.
			ok := callTool(cl, chat, alpha, "lookup")
			Expect(ok.failure).To(BeEmpty(), n)
			Expect(ok.tool).To(ContainSubstring(w.userID("editor")), n)
		}
	})

	It("keeps the automations and workflow steps of a person from reaching b once it is refused", func() {
		viewer := w.token(cluster.Owner, "viewer")
		flow := func(id string) string {
			out := okJSON(viewer, "POST", "/api/chats/workflows", map[string]any{"name": "Look " + id, "steps": []any{
				map[string]any{"id": "a", "kind": "addon", "config_version": 1, "config": map[string]any{"addon": id, "tool": "lookup"}},
				map[string]any{"id": "n", "kind": "inbox", "config_version": 1, "config": map[string]any{"title": "Done"}},
			}, "links": []any{map[string]any{"from": "a", "to": "n"}}}, 201)
			wf, _ := out["workflow"].(map[string]any)
			wid, _ := wf["id"].(string)
			Expect(wid).NotTo(BeEmpty(), "%v", out)
			return wid
		}
		onB, onUnknown := flow(beta), flow(unknown)
		w.setAddons("viewer", true, alpha)
		DeferCleanup(func() { w.setAddons("viewer", false) })
		for _, n := range nodes {
			cl := w.token(n, "viewer")
			pick := func(id string) string { return map[bool]string{true: onUnknown, false: onB}[id == unknown] }
			sameAnswer(n+" workflow", func(id string) *cluster.Response {
				return do(cl, "GET", "/api/chats/workflows/"+pick(id), nil)
			})
			sameAsUnknown(n+" step test", func(id string) *cluster.Response {
				return do(cl, "POST", "/api/chats/workflows/"+pick(id)+"/steps/a/test", map[string]any{})
			})
		}
	})

	It("lists every installed add-on with its title to the administrator who chooses a person's add-ons, on the owner and on a frontend", func() {
		for _, n := range nodes {
			var out struct {
				Addons []struct {
					ID    string `json:"id"`
					Title string `json:"title"`
				} `json:"addons"`
				Unavailable bool `json:"addons_unavailable"`
			}
			r := do(w.token(n, "admin"), "GET", "/api/auth/admin/features", nil)
			Expect(r.Status).To(Equal(200), "%s: %s", n, r.String())
			Expect(r.JSON(&out)).To(Succeed(), r.String())
			Expect(out.Unavailable).To(BeFalse(), "%s: %s", n, r.String())
			titles := map[string]string{}
			for _, a := range out.Addons {
				titles[a.ID] = a.Title
			}
			Expect(titles).To(And(HaveKey(alpha), HaveKey(beta)), "%s: %s", n, r.String())
			Expect(titles[alpha]).NotTo(BeEmpty(), "%s: %s", n, r.String())
		}
	})

	It("keeps the add-on feature as the outer gate for connectors", func() {
		for _, n := range nodes {
			outsider := w.token(n, "outsider")
			kinds := do(outsider, "GET", "/api/chats/connectors/kinds", nil)
			Expect(kinds.String()).NotTo(ContainSubstring(alpha), "%s: %s", n, kinds.String())
			Expect(kinds.String()).NotTo(ContainSubstring(beta), n)
			r := do(outsider, "POST", "/api/chats/connectors", map[string]any{"kind": alpha, "name": "Mine", "token": "t-1", "enabled": false})
			Expect(r.Status).NotTo(BeElementOf(200, 201), "%s: %s", n, r.String())
		}
	})
})
