package localai_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/pkg/system"
)

// The two-frontend specs again, on a real PostgreSQL and NATS server, with
// two frontends started in distributed mode as the server starts them.
// Set LOCALAI_TEST_POSTGRES_URL and LOCALAI_TEST_NATS_URL to run them.
var _ = Describe("Cluster-wide settings on PostgreSQL and NATS", Ordered, func() {
	var dsn, natsURL, pgURL string

	BeforeAll(func() {
		pg := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		pgURL = pg
		natsURL = os.Getenv("LOCALAI_TEST_NATS_URL")
		if pg == "" || natsURL == "" {
			Skip("LOCALAI_TEST_POSTGRES_URL and LOCALAI_TEST_NATS_URL are not both set")
		}
		// A schema of its own, so the tables of this run start empty.
		schema := fmt.Sprintf("settings_sync_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000)
		admin, err := gorm.Open(postgres.Open(pg), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		Expect(admin.Exec(`CREATE SCHEMA ` + schema).Error).To(Succeed())
		DeferCleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`).Error })
		u, err := url.Parse(pg)
		Expect(err).ToNot(HaveOccurred())
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	})

	type frontend struct {
		app *application.Application
		e   *echo.Echo
	}

	// The frontends of a cluster without S3 mount one data path: the blob
	// folder of Files is in it, and the database checks that every frontend
	// has the same one.
	var data string
	BeforeAll(func() {
		d, err := os.MkdirTemp("", "settings-real-data-*")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(d) })
		data = d
	})

	// start starts a frontend in distributed mode on the shared data path.
	// identity is the key file of its P2P identity; empty keeps the default,
	// <data path>/p2p/identity.key, which every frontend then shares.
	start := func(id, identity, file string) *frontend {
		dir, err := os.MkdirTemp("", "settings-real-*")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(dir) })
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(file), 0o600)).To(Succeed())
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		app, err := application.New(
			config.WithContext(ctx), config.WithSystemState(st),
			config.WithDynamicConfigDir(dir), config.WithDataPath(data),
			config.EnableDistributed, config.WithDistributedInstanceID(id), config.WithNatsURL(natsURL),
			config.WithAuthEnabled(true), config.WithAuthDatabaseURL(dsn),
		)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(app.Shutdown)
		Expect(app.ClusterSettings()).ToNot(BeNil(), "the cluster settings did not start")
		cfg := app.ApplicationConfig()
		cfg.P2P.DisableMDNS = true
		cfg.P2P.IdentityPath = identity
		e := echo.New()
		e.POST("/api/settings", UpdateSettingsEndpoint(app))
		return &frontend{app: app, e: e}
	}

	post := func(f *frontend, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.e.ServeHTTP(rec, req)
		return rec
	}

	ownIdentity := func() string {
		d, err := os.MkdirTemp("", "settings-real-id-*")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(d) })
		return filepath.Join(d, "identity.key")
	}

	It("removes an API key and turns host bash off on both frontends", func() {
		a := start("replica-a", "", `{"api_keys": ["sk-shared"], "chats_host_exec": "on", "p2p_public_dht": false}`)
		b := start("replica-b", "", `{"api_keys": ["sk-shared"], "chats_host_exec": "on", "p2p_public_dht": false}`)
		Expect(b.app.ApplicationConfig().ApiKeys).To(ContainElement("sk-shared"))

		rec := post(a, `{"api_keys": [], "chats_host_exec": "off"}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		Eventually(func() []string { return b.app.ApplicationConfig().ApiKeys }, 10*time.Second, 50*time.Millisecond).
			ShouldNot(ContainElement("sk-shared"))
		Eventually(func() string { return b.app.ApplicationConfig().ChatSelectionSnapshot().HostExec }, 10*time.Second, 50*time.Millisecond).
			Should(Equal("off"))
	})

	It("starts P2P on the other frontend, with its own identity", func() {
		a := start("replica-c", ownIdentity(), `{}`)
		b := start("replica-d", ownIdentity(), `{}`)

		rec := post(a, `{"p2p_mode": "connect", "p2p_public_dht": false}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		Eventually(func() bool {
			s, _ := b.app.P2P().Status(context.Background())
			return s.Running
		}, 20*time.Second, 100*time.Millisecond).Should(BeTrue())
		sa, _ := a.app.P2P().Status(context.Background())
		sb, _ := b.app.P2P().Status(context.Background())
		Expect(sb.PeerID).ToNot(Equal(sa.PeerID))

		Expect(post(a, `{"p2p_mode": "off"}`).Code).To(Equal(http.StatusOK))
		Eventually(func() bool {
			s, _ := b.app.P2P().Status(context.Background())
			return s.Running
		}, 20*time.Second, 100*time.Millisecond).Should(BeFalse())
	})

	status := func(f *frontend) (bool, string, string) {
		s, _ := f.app.P2P().Status(context.Background())
		return s.Running, s.Error, s.PeerID
	}
	// owner reads which frontend the database names as the one that runs
	// peer, and when it said so.
	owner := func(peer string) (string, time.Time) {
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		var row struct {
			InstanceID string
			UpdatedAt  time.Time
		}
		Expect(db.Raw(`SELECT instance_id, updated_at FROM p2p_identity_owners WHERE peer_id = ?`, peer).Scan(&row).Error).To(Succeed())
		raw, err := db.DB()
		Expect(err).ToNot(HaveOccurred())
		Expect(raw.Close()).To(Succeed())
		return row.InstanceID, row.UpdatedAt
	}
	// runs waits until one of the two runs the identity. These frontends
	// serve no peer link, so the other one says that it cannot reach it.
	runs := func(a, b *frontend, timeout time.Duration) (*frontend, string) {
		var runner *frontend
		var peer string
		Eventually(func() bool {
			ra, ea, pa := status(a)
			rb, eb, pb := status(b)
			switch {
			case ra && !rb && strings.Contains(eb, "cannot be reached"):
				runner, peer = a, pa
			case rb && !ra && strings.Contains(ea, "cannot be reached"):
				runner, peer = b, pb
			default:
				return false
			}
			return true
		}, timeout, 200*time.Millisecond).Should(BeTrue(), "not exactly one frontend runs the identity")
		return runner, peer
	}

	It("runs one peer identity on one of two frontends that share a data path", func() {
		a := start("replica-e", "", `{}`)
		b := start("replica-f", "", `{}`)

		rec := post(a, `{"p2p_mode": "connect", "p2p_public_dht": false}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		runner, peer := runs(a, b, 20*time.Second)
		by, _ := owner(peer)
		Expect(by).To(Equal(map[*frontend]string{a: "replica-e", b: "replica-f"}[runner]))
	})

	// The lock of a peer identity lives on a database session. When the
	// session ends, the frontend that ran the identity must stop its host,
	// and one frontend (it or the other) runs the identity again.
	It("stops P2P when the session of its identity lock ends, and one frontend takes over", func() {
		a := start("replica-g", "", `{}`)
		b := start("replica-h", "", `{}`)
		Expect(post(a, `{"p2p_mode": "connect", "p2p_public_dht": false}`).Code).To(Equal(http.StatusOK))
		_, peer := runs(a, b, 20*time.Second)
		_, claimed := owner(peer)

		// End the database session that holds the lock, as a database
		// restart or a network cut would.
		admin, err := gorm.Open(postgres.Open(pgURL), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).ToNot(HaveOccurred())
		key := advisorylock.KeyFromString("p2p-identity:" + peer)
		var ended int64
		Expect(admin.Raw(`SELECT count(pg_terminate_backend(pid)) FROM pg_locks
			WHERE locktype = 'advisory' AND classid = ? AND objid = ? AND objsubid = 1`,
			uint32(uint64(key)>>32), uint32(uint64(key))).Scan(&ended).Error).To(Succeed())
		Expect(ended).To(Equal(int64(1)), "the lock session was not found")

		// A new claim: the host stopped and one started again.
		Eventually(func() bool {
			by, at := owner(peer)
			return by != "" && at.After(claimed)
		}, 90*time.Second, 200*time.Millisecond).Should(BeTrue(), "no frontend runs the identity again")
		runs(a, b, 30*time.Second)
	})
})
