package localai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/natsauth"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A LocalAI instance that joins another one as a worker says which instance
// it is in a label. WithLoopGuard refuses the worker that would make a loop,
// before its join token is spent.
var _ = Describe("Registration of a worker that would make a loop", func() {
	var (
		ctx      context.Context
		registry *nodes.NodeRegistry
		joins    *cluster.JoinTokenStore
	)
	guard := WithLoopGuard(func(labels map[string]string) error {
		if labels["node.instance"] == "self" {
			return errors.New("the worker is this instance itself")
		}
		return nil
	})
	register := func(body string) (int, string) {
		GinkgoHelper()
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		h := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{},
			WithJoinTokens(joins, nil), WithRegistrationSecret(), guard)
		Expect(h(e.NewContext(req, rec))).To(Succeed())
		return rec.Code, rec.Body.String()
	}

	BeforeEach(func() {
		ctx = context.Background()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"),
			&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		registry, err = nodes.NewNodeRegistry(db)
		Expect(err).ToNot(HaveOccurred())
		joins, err = cluster.NewJoinTokenStore(db)
		Expect(err).ToNot(HaveOccurred())
	})

	It("refuses it with the reason, keeps the token and stores no node", func() {
		token, row, err := joins.Mint(ctx, cluster.JoinTokenRequest{})
		Expect(err).ToNot(HaveOccurred())
		code, body := register(`{"name":"b","join_token":"` + token + `","routable":false,"labels":{"node.instance":"self"}}`)
		Expect(code).To(Equal(http.StatusConflict))
		var out struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		Expect(json.Unmarshal([]byte(body), &out)).To(Succeed())
		Expect(out.Error.Message).To(Equal("the worker is this instance itself"))
		_, err = registry.GetByName(ctx, "b")
		Expect(err).To(HaveOccurred())

		rows, err := joins.List(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].ID).To(Equal(row.ID))
		Expect(rows[0].Uses).To(BeZero(), "a refused worker spent the token")
	})

	It("lets another instance join", func() {
		token, _, err := joins.Mint(ctx, cluster.JoinTokenRequest{})
		Expect(err).ToNot(HaveOccurred())
		code, body := register(`{"name":"b","join_token":"` + token + `","routable":false,"labels":{"node.instance":"other"}}`)
		Expect(code).To(Equal(http.StatusCreated), body)
	})
})
