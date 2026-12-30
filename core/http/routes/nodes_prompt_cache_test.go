package routes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/natsauth"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
	"github.com/mudler/LocalAI/pkg/sqlitedb"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The prompt cache routes of a node", func() {
	const (
		model = "1111111111111111"
		user  = "aaaaaaaaaaaaaaaa"
	)
	prompt := []int32{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	// body is a cache file (format version 2) of prompt.
	body := func() string {
		var list, out bytes.Buffer
		for _, v := range []any{int32(-1), uint32(1), uint32(len(prompt)), prompt, uint32(0)} {
			_ = binary.Write(&list, binary.LittleEndian, v) // a buffer takes every fixed-size value
		}
		for _, v := range []any{uint32(0x48434143), uint32(2), uint64(len(prompt)), uint64(0), uint64(list.Len()), uint64(len("state")), uint64(0), uint64(0)} {
			_ = binary.Write(&out, binary.LittleEndian, v)
		}
		return out.String() + list.String() + "state"
	}()
	var (
		ctx      = context.Background()
		e        *echo.Echo
		ledger   *promptcachesvc.DBLedger
		svc      *cluster.Service
		settings config.PromptCacheConfig
		id, cred string
	)

	call := func(method, path, body, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	join := func(name string) (string, string) {
		GinkgoHelper()
		rec := call(http.MethodPost, "/api/node/register", `{"name":"`+name+`","token":"reg","routes":["tunnel"],"routable":false}`, "")
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		var out map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		nodeID, _ := out["id"].(string)
		credential, _ := out["node_token"].(string)
		Expect(nodeID).NotTo(BeEmpty())
		Expect(credential).NotTo(BeEmpty(), rec.Body.String())
		return nodeID, credential
	}
	setup := func(autoApprove bool) {
		GinkgoHelper()
		db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "nodes.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})
		registry, err := nodes.NewNodeRegistry(db)
		Expect(err).NotTo(HaveOccurred())
		ledger, err = promptcachesvc.NewDBLedger(db)
		Expect(err).NotTo(HaveOccurred())
		objects, err := storage.NewFilesystemStore(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		settings = config.DefaultPromptCacheConfig()
		settings.Cluster, settings.ClusterMaxSizeMiB = true, 1
		svc, err = cluster.New(cluster.Service{DB: db, Objects: objects, Ledger: ledger, InstanceID: "fe",
			Settings: func() config.PromptCacheConfig { return settings }})
		Expect(err).NotTo(HaveOccurred())
		Expect(svc.CheckStore(ctx)).To(Succeed())
		e = echo.New()
		RegisterNodeSelfServiceRoutes(e, registry, "reg", autoApprove, nil, "", natsauth.Config{})
		RegisterNodePromptCacheRoutes(e, registry, func() *cluster.Service { return svc })
		id, cred = join("worker-1")
		Expect(ledger.RecordSync(ctx, promptcachesvc.NodeSync{NodeID: id, Incarnation: "i1"}, nil)).To(Succeed())
		Expect(svc.Routed(ctx, id, model, user)).To(Succeed())
	}
	base := func(node string) string { return "/api/node/" + node + "/prompt-cache" }
	ticketBody := func(incarnation string, size int64) string {
		sum := sha256.Sum256([]byte(body))
		b, err := json.Marshal(workerctl.PromptCacheTicketRequest{Incarnation: incarnation, Entry: workerctl.PromptCacheEntryRef{
			Backend: "llama-cpp", ModelDir: "00000000000000aa-" + model,
			Name: "cccccccccccccccc-" + user + "-" + pc.PrefixHash32(prompt) + ".cache",
			Size: size, NTokens: int64(len(prompt)), SHA256: hex.EncodeToString(sum[:]),
		}})
		Expect(err).NotTo(HaveOccurred())
		return string(b)
	}
	ticket := func() workerctl.PromptCacheTicketReply {
		GinkgoHelper()
		rec := call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", int64(len(body))), cred)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		var t workerctl.PromptCacheTicketReply
		Expect(json.Unmarshal(rec.Body.Bytes(), &t)).To(Succeed())
		return t
	}
	commit := func(t workerctl.PromptCacheTicketReply) *httptest.ResponseRecorder {
		return call(http.MethodPost, base(id)+"/tickets/"+strconv.FormatInt(t.ID, 10)+"/commit", `{"supersedes":["x"]}`, cred)
	}

	It("carries an entry to the store and back, for the node with its credential", func() {
		setup(true)
		t := ticket()
		Expect(call(http.MethodPut, t.URL, body, "reg").Code).To(Equal(http.StatusUnauthorized), "the registration token is no credential")
		Expect(call(http.MethodPut, t.URL, body, cred).Code).To(Equal(http.StatusNoContent))
		Expect(call(http.MethodGet, t.URL, "", cred).Code).To(Equal(http.StatusNotFound), "not committed")
		Expect(commit(t).Code).To(Equal(http.StatusNoContent))

		objects := "/objects/" + strconv.FormatInt(t.ID, 10)
		Expect(call(http.MethodGet, base(id)+objects, "", cred).Code).To(Equal(http.StatusNotFound), "the node that wrote it was not asked to pull it")

		id2, cred2 := join("worker-2")
		id3, cred3 := join("worker-3")
		refs, err := svc.Candidates(ctx, model, user, 16)
		Expect(err).NotTo(HaveOccurred())
		granted, err := svc.Grant(ctx, id2, refs)
		Expect(err).NotTo(HaveOccurred())
		Expect(granted).To(HaveLen(1))
		url := granted[0].URL
		Expect(url).To(Equal(base(id2) + objects))
		rec := call(http.MethodGet, url, "", cred2)
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal(body))
		Expect(rec.Header().Get("Content-Length")).To(Equal(strconv.Itoa(len(body))))
		Expect(call(http.MethodGet, url, "", cred3).Code).To(Equal(http.StatusUnauthorized), "the route of another node")
		Expect(call(http.MethodGet, url, "", "").Code).To(Equal(http.StatusUnauthorized))
		other := call(http.MethodGet, base(id3)+objects, "", cred3)
		Expect(other.Code).To(Equal(http.StatusNotFound), "the grant of another node")
		missing := call(http.MethodGet, base(id3)+"/objects/999", "", cred3)
		Expect(missing.Code).To(Equal(http.StatusNotFound))
		Expect(other.Body.String()).To(Equal(missing.Body.String()), "a node cannot probe for entries")
	})

	It("keeps an upload to the node that took the ticket", func() {
		setup(true)
		t := ticket()
		id2, cred2 := join("worker-2")
		n := strconv.FormatInt(t.ID, 10)
		Expect(call(http.MethodPut, base(id2)+"/objects/"+n, body, cred2).Code).To(Equal(http.StatusNotFound))
		Expect(call(http.MethodPost, base(id2)+"/tickets/"+n+"/commit", `{}`, cred2).Code).To(Equal(http.StatusNotFound))
		Expect(call(http.MethodPut, t.URL, body, cred).Code).To(Equal(http.StatusNoContent))
		Expect(call(http.MethodPost, base(id2)+"/tickets/"+n+"/commit", `{}`, cred2).Code).To(Equal(http.StatusNotFound))
		Expect(commit(t).Code).To(Equal(http.StatusNoContent))
		Expect(call(http.MethodPut, t.URL, body, cred).Code).To(Equal(http.StatusNotFound), "a finished entry takes no bytes")
	})

	It("answers with the status that tells the worker what to do", func() {
		setup(true)
		code := func(rec *httptest.ResponseRecorder) int { return rec.Code }
		Expect(code(call(http.MethodPost, base(id)+"/tickets", ticketBody("restarted", int64(len(body))), cred))).To(Equal(http.StatusConflict))
		Expect(code(call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", 2<<20), cred))).To(Equal(http.StatusRequestEntityTooLarge))
		Expect(code(call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", 0), cred))).To(Equal(http.StatusBadRequest))
		Expect(code(call(http.MethodPost, base(id)+"/tickets", `{`, cred))).To(Equal(http.StatusBadRequest))
		Expect(code(call(http.MethodPut, base(id)+"/objects/x", body, cred))).To(Equal(http.StatusBadRequest))
		Expect(code(call(http.MethodGet, base(id)+"/objects/x", "", cred))).To(Equal(http.StatusBadRequest))
		Expect(code(call(http.MethodPost, base(id)+"/tickets/x/commit", `{}`, cred))).To(Equal(http.StatusBadRequest))
		Expect(code(call(http.MethodPut, base(id)+"/objects/999", body, cred))).To(Equal(http.StatusNotFound))

		t := ticket()
		id2, cred2 := join("worker-2")
		Expect(ledger.RecordSync(ctx, promptcachesvc.NodeSync{NodeID: id2, Incarnation: "i1"}, nil)).To(Succeed())
		Expect(code(call(http.MethodPost, base(id2)+"/tickets", ticketBody("i1", int64(len(body))), cred2))).To(Equal(http.StatusPreconditionFailed), "no request of the user went to the node")
		Expect(svc.Routed(ctx, id2, model, user)).To(Succeed())
		Expect(code(call(http.MethodPost, base(id2)+"/tickets", ticketBody("i1", int64(len(body))), cred2))).To(Equal(http.StatusLocked), "a conflict would stop all uploads of the node")
		Expect(code(call(http.MethodPut, t.URL, body+" and more", cred))).To(Equal(http.StatusRequestEntityTooLarge))
		Expect(code(call(http.MethodPut, t.URL, strings.Replace(body, "state", "STATE", 1), cred))).To(Equal(http.StatusUnprocessableEntity))
		Expect(commit(t).Code).To(Equal(http.StatusUnprocessableEntity))
		Expect(commit(t).Code).To(Equal(http.StatusNotFound))

		Expect(ledger.AddPurge(ctx, promptcachesvc.Scope{All: true}, time.Now().Add(time.Minute))).To(BeNumerically(">", 0))
		Expect(ledger.RecordSync(ctx, promptcachesvc.NodeSync{NodeID: id, Incarnation: "i1", PurgedThrough: 1}, nil)).To(Succeed())
		Expect(code(call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", int64(len(body))), cred))).To(Equal(http.StatusGone))

		settings.Cluster = false
		Expect(code(call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", int64(len(body))), cred))).To(Equal(http.StatusServiceUnavailable))
		svc = nil
		Expect(code(call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", int64(len(body))), cred))).To(Equal(http.StatusServiceUnavailable))
	})

	It("takes the last uses of the entries of a node", func() {
		setup(true)
		t := ticket()
		Expect(call(http.MethodPut, t.URL, body, cred).Code).To(Equal(http.StatusNoContent))
		Expect(commit(t).Code).To(Equal(http.StatusNoContent))
		stored := func() (e cluster.Entry) {
			Expect(svc.DB.Take(&e).Error).To(Succeed())
			return e
		}
		Expect(svc.DB.Model(&cluster.Entry{}).Where("1 = 1").Update("last_use", time.Now().UTC().Add(-time.Hour)).Error).To(Succeed())
		var req workerctl.PromptCacheTicketRequest
		Expect(json.Unmarshal([]byte(ticketBody("i1", 1)), &req)).To(Succeed())
		uses, err := json.Marshal(workerctl.PromptCacheUsesRequest{Entries: []workerctl.PromptCacheEntryRef{req.Entry}})
		Expect(err).NotTo(HaveOccurred())
		_, cred2 := join("worker-2")
		Expect(call(http.MethodPost, base(id)+"/uses", string(uses), cred2).Code).To(Equal(http.StatusUnauthorized))
		Expect(stored().LastUse).To(BeTemporally("<", time.Now().Add(-time.Minute)))
		Expect(call(http.MethodPost, base(id)+"/uses", string(uses), cred).Code).To(Equal(http.StatusNoContent))
		Expect(stored().LastUse).To(BeTemporally("~", time.Now(), time.Minute))
		Expect(call(http.MethodPost, base(id)+"/uses", `{`, cred).Code).To(Equal(http.StatusBadRequest))
	})

	It("refuses a node that waits for its approval", func() {
		setup(false)
		rec := call(http.MethodPost, base(id)+"/tickets", ticketBody("i1", int64(len(body))), cred)
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
	})
})
