package studio

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("a tool switched off for an add-on run", func() {
	ctx := context.Background()
	rec := session.ChatRecord{ID: "c1", Principal: "alice", AgentID: "ag1", Origin: session.OriginAddon, OriginID: "dlg_x"}
	named := func(name string, set func(*session.Tool)) session.Tool {
		t := session.Tool{Name: name, Schema: json.RawMessage(`{"type":"object"}`),
			Run: func(context.Context, json.RawMessage) (string, error) { return "ran", nil }}
		if set != nil {
			set(&t)
		}
		return t
	}
	connector := func(name, id, original, title string) session.Tool {
		return named(name, func(t *session.Tool) { t.Source, t.SourceTitle = "connector:"+id+"/"+original, title })
	}
	offered := func(names []string, tools ...session.Tool) []string {
		// As a choice stored before tools had an ID.
		var excluded []delegations.ExcludedTool
		for _, n := range names {
			excluded = append(excluded, delegations.ExcludedTool{Name: n})
		}
		s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		s.d.AddonRunPolicy = func(context.Context, string, string, string) (AddonRunPolicy, bool, error) {
			return AddonRunPolicy{AgentID: "ag1", Inherit: true, Excluded: excluded}, true, nil
		}
		var out []string
		for _, t := range s.limitAddonRunTools(ctx, rec, tools) {
			out = append(out, t.Name)
		}
		return out
	}

	It("stays off when a second connector with the same name makes both take a prefix", func() {
		Expect(offered([]string{"send_email"},
			connector("work__send_email", "a", "send_email", "Work"),
			connector("home__send_email", "b", "send_email", "Home"))).To(BeEmpty())
	})

	It("stays off when the add-on stops or starts to replace a built-in name", func() {
		Expect(offered([]string{"addon__x__fetch"},
			named("web_fetch", func(t *session.Tool) { t.Provider, t.Identity = "x", "addon__x__fetch" }))).To(BeEmpty())
	})

	It("stays off under the add-on's own name once it replaces nothing", func() {
		s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		s.d.AddonRunPolicy = func(context.Context, string, string, string) (AddonRunPolicy, bool, error) {
			// Switched off while the add-on served it as web_fetch.
			return AddonRunPolicy{AgentID: "ag1", Inherit: true, Excluded: []delegations.ExcludedTool{{Name: "web_fetch", ID: "addon:addon__x__fetch"}}}, true, nil
		}
		Expect(s.limitAddonRunTools(ctx, rec, []session.Tool{named("addon__x__fetch", nil)})).To(BeEmpty())
	})

	It("is told apart from another tool of its name by who serves it", func() {
		home := connector("send_email", "b", "send_email", "Home")
		off := []delegations.ExcludedTool{{Name: "send_email", ID: "connector:a/send_email"}}
		s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		s.d.AddonRunPolicy = func(context.Context, string, string, string) (AddonRunPolicy, bool, error) {
			return AddonRunPolicy{AgentID: "ag1", Inherit: true, Excluded: off}, true, nil
		}
		names := func(tools ...session.Tool) []string {
			var out []string
			for _, t := range s.limitAddonRunTools(ctx, rec, tools) {
				out = append(out, t.Name)
			}
			return out
		}
		// Both there, then the switched-off one renamed: only it is off.
		Expect(names(connector("work__send_email", "a", "send_email", "Work"), connector("home__send_email", "b", "send_email", "Home"))).To(ConsistOf("home__send_email"))
		Expect(names(connector("send_email", "a", "send_email", "Renamed"))).To(BeEmpty())
		// The switched-off one is gone: a tool of its name is not known to
		// be another, so it stays off.
		Expect(names(home)).To(BeEmpty())
	})
})
