//go:build auth

package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// heldAddons is an add-on broker with no tools that holds one write.
type heldAddons struct {
	studio.AddonTools
	confirmed *[]string
}

func (heldAddons) Tools(context.Context, string) ([]studio.AddonTool, error) { return nil, nil }

func (heldAddons) HeldState(context.Context, string, string) (studio.AddonHeld, error) {
	return studio.AddonHeld{State: "pending", Digest: "digest-secret"}, nil
}

func (a heldAddons) ConfirmHeld(ctx context.Context, _, id, _ string) (studio.AddonHeldResult, error) {
	p, _ := studio.PersonConfirm(ctx)
	*a.confirmed = append(*a.confirmed, id+" "+p.UserID)
	return studio.AddonHeldResult{Applied: true}, nil
}

func (heldAddons) CancelHeld(context.Context, string, string) error { return nil }

var _ = Describe("Answering and approving a handover job over HTTP", func() {
	var (
		s         *studioServer
		parent    string
		confirmed []string
	)
	const worker = "chat_worker_http"

	BeforeEach(func() {
		ctx := context.Background()
		confirmed = nil
		s = newStudioServerWith(newTestFiles(), func(d *studio.Deps) { d.AddonTools = heldAddons{confirmed: &confirmed} })
		hs, err := handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		h, err := studio.NewHandovers(s.svc, studio.HandoverOptions{Store: hs, Bindings: s.connStore, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		s.svc.SetHandovers(h)
		DeferCleanup(h.Close)
		parent = s.create("alice")
		now := time.Now().UTC()
		Expect(s.store.CreateChat(ctx, session.ChatRecord{ID: worker, Principal: "alice", ParentID: parent, Kind: session.KindSubAgent,
			Title: "Sub-agent Researcher: research", Model: "test-model", Created: now, Updated: now})).To(Succeed())
		open := func(code, kind, text string) handover.Request {
			return handover.Request{Code: code, Kind: kind, Text: text, Status: handover.RequestOpen, Asked: now, Expires: now.Add(time.Hour)}
		}
		change := open("APPR", "approval", "Write a doc\nacme/docs\n- title: <b>Q3</b>")
		change.Proposal, change.Digest = "proposal-secret", "digest-secret"
		change.Connection = "Team notes"
		Expect(hs.Add(ctx, handover.Job{ID: "job1", Owner: "alice", ParentChat: parent, WorkerChat: worker, AgentID: "a1", AgentName: "Researcher",
			Code: "K7PQ", State: handover.StateWaitingAnswer, Requests: []handover.Request{open("QUES", "question", "only 2025?"), change},
			Created: now, Updated: now}, 4)).To(Succeed())
	})

	url := func(action string) string { return "/api/chats/" + parent + "/agents/" + worker + "/" + action }
	// page is a request of the person's own tab with the confirmation header.
	page := func(user, action, confirm string, body any) *httptest.ResponseRecorder {
		req := s.request(user, http.MethodPost, url(action), body)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("X-LocalAI-Confirm", confirm)
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec
	}

	It("lists the job with its open requests and none of the hold", func() {
		rec := s.do("alice", http.MethodGet, "/api/chats/"+parent+"/agents", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Body.String()).NotTo(ContainSubstring("secret"))
		var out struct {
			SubAgents []struct {
				Handover struct {
					Code, State string
					Requests    []map[string]any
				} `json:"handover"`
			} `json:"sub_agents"`
		}
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		j := out.SubAgents[0].Handover
		Expect(j.Code).To(Equal("K7PQ"))
		Expect(j.State).To(Equal("waiting_answer"))
		Expect(j.Requests).To(HaveLen(2))
		Expect(j.Requests[0]).To(HaveKeyWithValue("text", "only 2025?"))
		Expect(j.Requests[1]).To(HaveKeyWithValue("text", "Write a doc (acme/docs)\n- title: <b>Q3</b>"))
		Expect(j.Requests[1]).To(HaveKeyWithValue("connection", "Team notes"))
		Expect(j.Requests[0]).NotTo(HaveKey("connection"))
		for i, r := range j.Requests {
			Expect(r).To(HaveLen(5 + i))
			for _, k := range []string{"code", "kind", "text", "status", "expires"} {
				Expect(r).To(HaveKey(k))
			}
		}
	})

	It("answers a question of the person's own job once", func() {
		body := map[string]any{"request": "QUES", "text": "yes"}
		Expect(s.do("bob", http.MethodPost, url("answer"), body).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("carol", http.MethodPost, url("answer"), body).Code).To(Equal(http.StatusForbidden), "chats revoked")
		Expect(s.do("alice", http.MethodPost, url("answer"), map[string]any{"request": "QUES"}).Code).To(Equal(http.StatusBadRequest))
		rec := s.do("alice", http.MethodPost, url("answer"), body)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(s.do("alice", http.MethodPost, url("answer"), body).Code).To(Equal(http.StatusConflict))
	})

	It("takes a decision only from the person's own browser session", func() {
		body := map[string]any{"request": "APPR", "approve": true}
		Expect(s.do("alice", http.MethodPost, url("approve"), body).Code).To(Equal(http.StatusForbidden), "no confirmation header")
		Expect(page("alice", "approve", "QUES", body).Code).To(Equal(http.StatusForbidden), "the header names another request")
		Expect(confirmed).To(BeEmpty())
		Expect(page("bob", "approve", "APPR", body).Code).To(Equal(http.StatusNotFound))
		Expect(page("alice", "approve", "APPR", map[string]any{"request": "APPR"}).Code).To(Equal(http.StatusBadRequest), "no decision")
		rec := page("alice", "approve", "APPR", body)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(confirmed).To(Equal([]string{"proposal-secret alice"}))
		Expect(page("alice", "approve", "APPR", body).Code).To(Equal(http.StatusConflict))
		Expect(confirmed).To(HaveLen(1))
	})
})
