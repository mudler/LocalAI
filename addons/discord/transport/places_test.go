// SPDX-License-Identifier: MIT
package transport_test

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/discord/transport"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the op places", func() {
	const (
		otherGuild = "200000000000000002"
		modRole    = "600000000000000001"
		view       = 1 << 10
		write      = 1 << 11
		admin      = 1 << 3
	)
	var (
		f  *fakeDiscord
		rt *transport.Runtime
	)
	BeforeEach(func() {
		f = newFakeDiscord()
		rt = f.runtime(nil)
		DeferCleanup(func() { rt.Close(); f.Close() })
	})

	answer := func(v any) func(restCall) reply {
		return func(restCall) reply { return reply{Body: jsonOf(v)} }
	}
	guild := func(id, name string, perms int) map[string]any {
		return map[string]any{"id": id, "name": name, "permissions": strconv.Itoa(perms)}
	}
	over := func(id string, typ, allow, deny int) map[string]any {
		return map[string]any{"id": id, "type": typ, "allow": strconv.Itoa(allow), "deny": strconv.Itoa(deny)}
	}
	channel := func(id, name string, typ int, overs ...map[string]any) map[string]any {
		return map[string]any{"id": id, "name": name, "type": typ, "permission_overwrites": overs}
	}
	list := func() contract.ConnectorResponse {
		return call(rt, contract.ConnectorRequest{Op: contract.ConnectorOpPlaces})
	}

	It("lists the text channels that the bot can post in", func() {
		f.on["GET /users/@me/guilds"] = answer([]any{guild(guildID, "Acme", view|write)})
		f.on["GET /guilds/:id/members/:id"] = answer(map[string]any{"roles": []string{modRole}})
		f.on["GET /guilds/:id/channels"] = answer([]any{
			channel("300000000000000001", "general", 0),
			channel("300000000000000002", "news", 5),
			channel("300000000000000003", "voice", 2),
			channel("300000000000000004", "category", 4),
			channel("300000000000000005", "hidden", 0, over(guildID, 0, 0, view)),
			channel("300000000000000006", "read-only", 0, over(guildID, 0, 0, write)),
			channel("300000000000000007", "mods", 0, over(guildID, 0, 0, view), over(modRole, 0, view, 0)),
			channel("300000000000000008", "muted", 0, over(botID, 1, 0, write)),
			channel("300000000000000009", "invited", 0, over(guildID, 0, 0, view), over(botID, 1, view, 0)),
		})
		out := list()
		Expect(out.Error).To(BeNil())
		Expect(out.Places).To(Equal([]contract.ConnectorPlace{
			{ID: "300000000000000001", Name: "general"},
			{ID: "300000000000000002", Name: "news"},
			{ID: "300000000000000007", Name: "mods", Private: true},
			{ID: "300000000000000009", Name: "invited", Private: true},
		}))
	})

	It("lets an administrator bot post anywhere, pages the servers and names them apart", func() {
		f.on["GET /users/@me/guilds"] = func(c restCall) reply {
			if c.Query.Get("after") == "" {
				page := []any{}
				for range 199 {
					page = append(page, guild("100000000000000009", "Empty", 0))
				}
				return reply{Body: jsonOf(append(page, guild(guildID, "Acme", admin)))}
			}
			Expect(c.Query.Get("after")).To(Equal(guildID))
			return reply{Body: jsonOf([]any{guild(otherGuild, "Beta", view|write)})}
		}
		f.on["GET /guilds/:id/members/:id"] = answer(map[string]any{"roles": []string{}})
		f.on["GET /guilds/:id/channels"] = func(c restCall) reply {
			switch {
			case strings.Contains(c.Path, otherGuild):
				return reply{Body: jsonOf([]any{channel("300000000000000012", "general", 0)})}
			case strings.Contains(c.Path, guildID):
				return reply{Body: jsonOf([]any{channel("300000000000000011", "general", 0, over(guildID, 0, 0, view|write))})}
			}
			return reply{Status: 403, Body: `{"code":50001,"message":"Missing Access"}`}
		}
		out := list()
		Expect(out.Error).To(BeNil())
		Expect(out.Places).To(Equal([]contract.ConnectorPlace{
			{ID: "300000000000000011", Name: "general (Acme)", Private: true},
			{ID: "300000000000000012", Name: "general (Beta)"},
		}))
	})

	two := func(second func(restCall) reply) {
		f.on["GET /users/@me/guilds"] = answer([]any{guild(guildID, "Acme", view|write), guild(otherGuild, "Beta", view|write)})
		f.on["GET /guilds/:id/members/:id"] = answer(map[string]any{"roles": []string{}})
		f.on["GET /guilds/:id/channels"] = func(c restCall) reply {
			if strings.Contains(c.Path, otherGuild) {
				return second(c)
			}
			return reply{Body: jsonOf([]any{channel("300000000000000011", "general", 0)})}
		}
	}

	It("keeps the servers it read when the time is up, and says that there are more", func() {
		rt.API.PlacesBudget = 300 * time.Millisecond
		two(func(restCall) reply {
			time.Sleep(time.Second)
			return reply{Body: `[]`}
		})
		began := time.Now()
		out := list()
		Expect(time.Since(began)).To(BeNumerically("<", 900*time.Millisecond))
		Expect(out.Error).To(BeNil())
		Expect(out.Places).To(Equal([]contract.ConnectorPlace{{ID: "300000000000000011", Name: "general (Acme)"}}))
		Expect(out.Truncated).To(BeTrue())
	})

	It("says that there are more when a server could not be read", func() {
		two(func(restCall) reply { return reply{Status: 429, Body: `{"retry_after":5}`} })
		out := list()
		Expect(out.Error).To(BeNil())
		Expect(out.Places).To(HaveLen(1))
		Expect(out.Truncated).To(BeTrue())
	})

	It("cuts long names so that the server still shows", func() {
		long := strings.Repeat("é", 100)
		f.on["GET /users/@me/guilds"] = answer([]any{guild(guildID, long, view|write), guild(otherGuild, "Beta", view|write)})
		f.on["GET /guilds/:id/members/:id"] = answer(map[string]any{"roles": []string{}})
		f.on["GET /guilds/:id/channels"] = answer([]any{channel("300000000000000011", long, 0)})
		out := list()
		Expect(out.Places).To(HaveLen(2))
		Expect(out.Places[0].Name).To(HaveSuffix("é)"))
		Expect(out.Places[1].Name).To(HaveSuffix(" (Beta)"))
		for _, p := range out.Places {
			Expect(utf8.RuneCountInString(p.Name)).To(BeNumerically("<=", 80))
			Expect(len(p.Name)).To(BeNumerically("<=", contract.MaxConnectorPlaceName))
		}
	})

	It("reports a refused token without repeating it", func() {
		f.on["GET /users/@me"] = func(restCall) reply { return reply{Status: 401, Body: `{"message":"401"}`} }
		out := list()
		Expect(out.Error.Code).To(Equal(contract.ConnectorUnauthorized))
		Expect(out.Error.Message).NotTo(ContainSubstring("SECRET"))
	})

	It("fails when no server can be read", func() {
		f.on["GET /users/@me/guilds"] = answer([]any{guild(guildID, "Acme", view|write)})
		out, err := rt.Connector(context.Background(), contract.ConnectorRequest{Op: contract.ConnectorOpPlaces, Kind: "discord", Token: secretToken})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Error.Code).To(Equal(contract.ConnectorFailed))
	})
})
