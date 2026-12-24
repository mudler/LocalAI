package addons_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/gateway/carriertest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a delegation saved on a frontend of the add-on owner", func() {
	var (
		store   delegations.Store
		front   func(context.Context, contract.Actor, string) (DelegationAsks, bool, error)
		onOwner func(context.Context, contract.Actor, string) (DelegationAsks, bool, error)
		e       *echo.Echo
		dropped bool
		broken  bool
		tools   []DelegationToolOption
	)
	local := auth.AddonLocalOwnerID
	admin := contract.Actor{UserID: local, CredentialID: local, Mode: auth.AddonModeLocalOwner}

	BeforeEach(func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		DeferCleanup(func() {
			_ = filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
				if err == nil && i.IsDir() {
					_ = os.Chmod(p, 0700)
				}
				return nil
			})
		})
		manager, err := carriertest.OwnerManager(ctx, dir, admin, "runner", carriertest.FollowingAddon)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(manager.Close)
		owner := &gateway.Gateway{Manager: manager, Revalidate: func(context.Context, contract.Actor) error { return nil }}
		net, err := carriertest.New(func() *gateway.Gateway { return owner })
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(net.Close)
		front, onOwner = GatewayDelegationAsks(net.Frontend(carriertest.FrontA)), GatewayDelegationAsks(owner)
		store, err = delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		dropped, broken = false, false
		tools = []DelegationToolOption{{Name: "send_mail", Origin: "host", Hash: "m"}, {Name: "web_search", Origin: "host", Hash: "s"}}

		deps := DelegationDeps{
			Asks: func(ctx context.Context, a contract.Actor, id string) (DelegationAsks, bool, error) {
				asks, ok, err := front(ctx, a, id)
				if dropped { // a version without runTools is installed
					asks.Delegation, asks.RunToolsSince = nil, 0
				}
				return asks, ok, err
			},
			Store: store,
			Owner: func(string) string { return local },
			Agents: func(context.Context, string) ([]DelegationAgentOption, error) {
				return []DelegationAgentOption{{ID: "ag1", Name: "Worker"}}, nil
			},
			AgentTools: func(context.Context, string, string) (AgentToolChoices, error) {
				if broken {
					return AgentToolChoices{}, errors.New("studio: a folder of the agent is missing")
				}
				return AgentToolChoices{Tools: tools}, nil
			},
		}
		e = echo.New()
		mode := WithOwnership(auth.AddonModeLocalOwner)
		e.PUT("/api/addons/:id/delegation", PutDelegation(deps, nil, mode))
		e.GET("/api/addons/:id/delegation", GetDelegation(deps, nil, mode))
	})
	put := func(body string) {
		r := httptest.NewRequest(http.MethodPut, "/api/addons/runner/delegation", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set(ConfirmHeader, "runner")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		Expect(rec.Code).To(Equal(200), rec.Body.String())
		var out DelegationResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
	}
	stored := func() delegations.DelegatedAgent {
		d, _, err := store.Get(context.Background(), local, "runner")
		Expect(err).NotTo(HaveOccurred())
		a, ok := d.AgentByID("ag1")
		Expect(ok).To(BeTrue())
		return a
	}
	const (
		inherit = `{"agent":"ag1","toolMode":"inherit","agentTools":[],"excludedTools":["send_mail"]}`
		list    = `{"agent":"ag1","agentTools":["web_search"],"agentToolHashes":{"web_search":"s"}}`
	)

	It("asks of the add-on what the owner does, also since when it takes runTools", func() {
		there, _, err := onOwner(context.Background(), admin, "runner")
		Expect(err).NotTo(HaveOccurred())
		Expect(there.RunToolsSince).To(Equal(uint64(1)))
		here, _, err := front(context.Background(), admin, "runner")
		Expect(err).NotTo(HaveOccurred())
		Expect(here).To(Equal(there))
		put(inherit)
		Expect(stored().RunToolsSince).To(Equal(uint64(1)))
	})

	It("keeps what was switched off through any number of saves of a list", func() {
		put(inherit)
		dropped = true
		for range 3 {
			put(list)
			Expect(stored().Inherits()).To(BeFalse())
			Expect(stored().Excluded).To(HaveLen(1))
			Expect(stored().Excluded[0].Name).To(Equal("send_mail"))
		}
		// Also a save while the agent cannot be read.
		broken = true
		put(list)
		Expect(stored().Excluded).To(HaveLen(1))
	})

	It("keeps a connector tool off when the connector is added again under another title", func() {
		send := func(name, connector string) DelegationToolOption {
			id := "connector:" + connector + "/send_email"
			return DelegationToolOption{Name: name, ID: id, Origin: id, Hash: "e"}
		}
		tools = []DelegationToolOption{send("send_email", "old")}
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"excludedTools":["send_email"]}`)
		tools = []DelegationToolOption{send("work__send_email", "new")}
		r := httptest.NewRequest(http.MethodGet, "/api/addons/runner/delegation", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		var page DelegationResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &page)).To(Succeed())
		Expect(page.DelegatedAgents[0].ExcludedTools).To(Equal([]string{"work__send_email"}))
		// A save that lists what the page shows as off.
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"excludedTools":["work__send_email"]}`)
		refs := delegations.ToolRef{Name: "work__send_email", ID: "connector:new/send_email"}
		Expect(delegations.Excludes(stored().Excluded, refs, map[string]bool{refs.ID: true})).To(BeTrue())

		// Turned on, it stays on.
		put(`{"agent":"ag1","toolMode":"inherit","agentTools":[],"excludedTools":[]}`)
		Expect(delegations.Excludes(stored().Excluded, refs, map[string]bool{refs.ID: true})).To(BeFalse())
	})
})
