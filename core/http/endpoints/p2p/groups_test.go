package p2p_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"

	. "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pgroups"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type staticKind struct {
	kind p2pgroups.Kind
	list []p2pgroups.Resource
}

func (s staticKind) Kind() p2pgroups.Kind { return s.kind }
func (s staticKind) List(context.Context) ([]p2pgroups.Resource, error) {
	return s.list, nil
}

var _ = Describe("sharing group handlers", func() {
	var e *echo.Echo

	do := func(method, path, body string, ctx context.Context) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if ctx != nil {
			req = req.WithContext(ctx)
		}
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	decode := func(rec *httptest.ResponseRecorder, v any) {
		Expect(json.Unmarshal(rec.Body.Bytes(), v)).To(Succeed(), rec.Body.String())
	}

	BeforeEach(func() {
		st, err := p2pgroups.NewJSONStore("")
		Expect(err).NotTo(HaveOccurred())
		svc := p2pgroups.New(st, p2pgroups.Directory{
			Peers: func(context.Context) ([]p2pgroups.Peer, error) {
				return []p2pgroups.Peer{{PeerID: "peer-a", Label: "A"}, {PeerID: "peer-b", Label: "B"}}, nil
			},
		})
		svc.RegisterKind(staticKind{kind: p2pgroups.KindRemote, list: []p2pgroups.Resource{{ID: "r1", Name: "Home GPU"}}})
		e = echo.New()
		e.GET("/api/p2p/groups", ListGroupsEndpoint(svc))
		e.POST("/api/p2p/groups", CreateGroupEndpoint(svc))
		e.GET("/api/p2p/groups/matrix", GroupMatrixEndpoint(svc))
		e.GET("/api/p2p/groups/shares", MyGroupSharesEndpoint(svc))
		e.GET("/api/p2p/groups/:id", GetGroupEndpoint(svc))
		e.PATCH("/api/p2p/groups/:id", UpdateGroupEndpoint(svc))
		e.DELETE("/api/p2p/groups/:id", DeleteGroupEndpoint(svc))
		e.PUT("/api/p2p/groups/:id/shares", SetGroupSharesEndpoint(svc))
		e.POST("/api/p2p/groups/:id/shares", AssignGroupShareEndpoint(svc))
		e.DELETE("/api/p2p/groups/:id/shares", UnassignGroupShareEndpoint(svc))
	})

	It("creates, lists, updates and deletes a group", func() {
		rec := do(http.MethodPost, "/api/p2p/groups", `{"name":"Famiglia","members":["peer-a"]}`, nil)
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		var g p2pgroups.GroupView
		decode(rec, &g)

		var list GroupList
		decode(do(http.MethodGet, "/api/p2p/groups", "", nil), &list)
		Expect(list.Groups).To(HaveLen(1))

		rec = do(http.MethodPatch, "/api/p2p/groups/"+g.ID, `{"name":"Casa"}`, nil)
		Expect(rec.Code).To(Equal(http.StatusOK))
		decode(rec, &g)
		Expect(g.Name).To(Equal("Casa"))
		Expect(g.Members).To(HaveLen(1))

		Expect(do(http.MethodDelete, "/api/p2p/groups/"+g.ID, "", nil).Code).To(Equal(http.StatusOK))
		Expect(do(http.MethodGet, "/api/p2p/groups/"+g.ID, "", nil).Code).To(Equal(http.StatusNotFound))
		Expect(do(http.MethodDelete, "/api/p2p/groups/"+g.ID, "", nil).Code).To(Equal(http.StatusNotFound))
	})

	It("answers 400 for a bad group and 409 for a name that is taken", func() {
		Expect(do(http.MethodPost, "/api/p2p/groups", `{"name":""}`, nil).Code).To(Equal(http.StatusBadRequest))
		Expect(do(http.MethodPost, "/api/p2p/groups", `{"name":"X","members":["stranger"]}`, nil).Code).To(Equal(http.StatusBadRequest))
		Expect(do(http.MethodPost, "/api/p2p/groups", `{"name":"X"}`, nil).Code).To(Equal(http.StatusCreated))
		Expect(do(http.MethodPost, "/api/p2p/groups", `{"name":"x"}`, nil).Code).To(Equal(http.StatusConflict))
		Expect(do(http.MethodPost, "/api/p2p/groups", `not json`, nil).Code).To(Equal(http.StatusBadRequest))
	})

	It("assigns a share, shows it in the matrix and to a member over P2P only", func() {
		var g p2pgroups.GroupView
		decode(do(http.MethodPost, "/api/p2p/groups", `{"name":"Famiglia","members":["peer-a"]}`, nil), &g)

		Expect(do(http.MethodPost, "/api/p2p/groups/"+g.ID+"/shares", `{"kind":"remote","id":"nope"}`, nil).Code).To(Equal(http.StatusBadRequest))
		Expect(do(http.MethodPost, "/api/p2p/groups/"+g.ID+"/shares", `{"kind":"remote","id":"r1"}`, nil).Code).To(Equal(http.StatusOK))

		var m p2pgroups.Matrix
		decode(do(http.MethodGet, "/api/p2p/groups/matrix", "", nil), &m)
		Expect(m.Rows).To(HaveLen(1))
		Expect(m.Rows[0].Groups).To(ConsistOf(g.ID))

		Expect(do(http.MethodGet, "/api/p2p/groups/shares", "", nil).Code).To(Equal(http.StatusNotFound), "not over P2P")
		var mine GroupShares
		decode(do(http.MethodGet, "/api/p2p/groups/shares", "", WithPeer(context.Background(), "peer-a")), &mine)
		Expect(mine.Shares).To(HaveLen(1))
		Expect(mine.Shares[0].Name).To(Equal("Home GPU"))
		decode(do(http.MethodGet, "/api/p2p/groups/shares", "", WithPeer(context.Background(), "peer-b")), &mine)
		Expect(mine.Shares).To(BeEmpty())

		rec := do(http.MethodDelete, "/api/p2p/groups/"+g.ID+"/shares?kind=remote&rid=r1", "", nil)
		Expect(rec.Code).To(Equal(http.StatusOK))
		decode(do(http.MethodGet, "/api/p2p/groups/shares", "", WithPeer(context.Background(), "peer-a")), &mine)
		Expect(mine.Shares).To(BeEmpty())

		rec = do(http.MethodPut, "/api/p2p/groups/"+g.ID+"/shares", `{"shares":[{"kind":"remote","id":"r1"}]}`, nil)
		Expect(rec.Code).To(Equal(http.StatusOK))
		decode(rec, &g)
		Expect(g.Shares).To(HaveLen(1))
		rec = do(http.MethodPut, "/api/p2p/groups/"+g.ID+"/shares", `{}`, nil)
		decode(rec, &g)
		Expect(g.Shares).To(BeEmpty())
	})
})
