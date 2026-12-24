package localai

import (
	"context"
	"encoding/json"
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

// A frontend with no registration token accepts a registration with no proof,
// as it always did. WithRegistrationSecret closes that: it is set where no
// account protects the frontend, so that a worker never joins without a
// secret there. These specs run on SQLite and need no container.
var _ = Describe("Registration of a worker when a secret is required", func() {
	var (
		ctx      context.Context
		registry *nodes.NodeRegistry
		joins    *cluster.JoinTokenStore
	)

	register := func(body, bearer string, options ...RegisterOption) (int, map[string]any, string) {
		GinkgoHelper()
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		options = append([]RegisterOption{WithJoinTokens(joins, nil)}, options...)
		// No registration token, and new nodes are approved at once: the most
		// open frontend there is.
		h := RegisterNodeEndpoint(registry, "", true, nil, "", natsauth.Config{}, options...)
		Expect(h(e.NewContext(req, rec))).To(Succeed())
		var resp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec.Code, resp, rec.Body.String()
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

	It("keeps a frontend with no registration token open by default", func() {
		code, _, _ := register(`{"name":"w","address":"10.0.0.1:50051"}`, "")
		Expect(code).To(Equal(http.StatusCreated))
	})

	It("refuses a registration with no proof and stores no node", func() {
		code, _, body := register(`{"name":"w","address":"10.0.0.1:50051"}`, "", WithRegistrationSecret())
		Expect(code).To(Equal(http.StatusUnauthorized))
		Expect(body).To(ContainSubstring("join token"))
		_, err := registry.GetByName(ctx, "w")
		Expect(err).To(HaveOccurred(), "the refused worker must not be in the registry")
	})

	It("refuses a registration token that the frontend does not have", func() {
		code, _, _ := register(`{"name":"w","address":"10.0.0.1:50051","token":"guess"}`, "", WithRegistrationSecret())
		Expect(code).To(Equal(http.StatusUnauthorized))
	})

	It("accepts a join token, and then the own credential of the node", func() {
		token, _, err := joins.Mint(ctx, cluster.JoinTokenRequest{AutoApprove: true})
		Expect(err).ToNot(HaveOccurred())
		code, resp, _ := register(`{"name":"w","address":"10.0.0.1:50051","join_token":"`+token+`"}`, "", WithRegistrationSecret())
		Expect(code).To(Equal(http.StatusCreated))
		credential, _ := resp["node_token"].(string)
		Expect(credential).ToNot(BeEmpty())

		code, _, _ = register(`{"name":"w","address":"10.0.0.1:50051"}`, credential, WithRegistrationSecret())
		Expect(code).To(Equal(http.StatusCreated))
	})
})
