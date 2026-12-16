// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// An automation goes to a file without what belongs to the account, and comes
// back turned off. An administrator can stop and delete a workflow of anyone.
var _ = Describe("Automation files and workflow oversight", func() {
	var s *studioServer

	BeforeEach(func() {
		s = newStudioServer()
		ws, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(s.svc, studio.WorkflowOptions{Store: ws, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		s.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
	})

	made := func() (agentID, trigID, wfID, secret string) {
		rec := s.do("alice", http.MethodPost, "/api/chats/agents", map[string]any{"name": "Helper", "instructions": "Help.", "model": "test-model"})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		agentID = decodeJSON(rec)["id"].(string)
		// The trigger is off: a workflow with problems (the add-on below is not
		// installed) cannot take over a live one.
		rec = s.do("alice", http.MethodPost, "/api/chats/triggers", map[string]any{"name": "Bookings", "prompt": "Go.", "kind": "event", "source": "webhook",
			"enabled": false, "agent_id": agentID, "acts": []string{"act.send"}})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		trigID, secret = decodeJSON(rec)["id"].(string), decodeJSON(rec)["secret"].(string)
		rec = s.do("alice", http.MethodPost, "/api/chats/workflows", map[string]any{"name": "Bookings", "trigger_id": trigID, "acts": []string{"act.send"},
			"limits": map[string]any{}, "links": []any{map[string]any{"from": "start", "to": "a"}},
			"steps": []any{
				map[string]any{"id": "start", "kind": "start", "config_version": 1, "config": map[string]any{}},
				map[string]any{"id": "a", "kind": "agent", "config_version": 1, "config": map[string]any{"agent": agentID, "send": true}},
				map[string]any{"id": "m", "kind": "send", "config_version": 1, "config": map[string]any{"connection": "PRIVATE-CONN", "channel": "PRIVATE-CHANNEL", "text": "Hi"}},
				map[string]any{"id": "t", "kind": "addon", "config_version": 1, "config": map[string]any{"addon": "rooms", "tool": "book", "args": map[string]any{"api_key": "PRIVATE-KEY", "room": "blue"}}},
			}})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		wfID = decodeJSON(rec)["workflow"].(map[string]any)["id"].(string)
		return
	}

	It("exports without secrets, grants or ids and imports turned off", func() {
		agentID, trigID, wfID, secret := made()
		rec := s.do("alice", http.MethodGet, "/api/chats/triggers/"+trigID+"/export", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		body := rec.Body.String()
		for _, private := range []string{secret, agentID, trigID, wfID, "PRIVATE-", "act.send", `"send":true`} {
			Expect(body).NotTo(ContainSubstring(private))
		}
		Expect(body).To(ContainSubstring(`localai.automation/1`))
		Expect(body).To(ContainSubstring(`"agents":["Helper"]`))
		Expect(body).To(ContainSubstring(`"addons":["rooms"]`))
		Expect(s.do("alice", http.MethodGet, "/api/chats/workflows/"+wfID+"/export", nil).Body.String()).To(MatchJSON(body))
		Expect(s.do("bob", http.MethodGet, "/api/chats/triggers/"+trigID+"/export", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("", http.MethodGet, "/api/chats/triggers/"+trigID+"/export", nil).Code).To(Equal(http.StatusUnauthorized))

		var file map[string]any
		Expect(json.Unmarshal([]byte(body), &file)).To(Succeed())
		// A hand-edited file gets no secret, grant or switch through.
		start := file["start"].(map[string]any)
		start["enabled"], start["acts"], start["secret"] = true, []string{"act.send"}, "a-secret-from-the-file"
		file["workflow"].(map[string]any)["acts"] = []string{"act.send"}
		rec = s.do("bob", http.MethodPost, "/api/chats/automations/import", map[string]any{"file": file})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		out := decodeJSON(rec)
		Expect(out["missing_agents"]).To(ConsistOf("Helper"))
		Expect(out["missing_addons"]).To(ConsistOf("rooms"))
		trig := decodeJSON(s.do("bob", http.MethodGet, "/api/chats/triggers/"+out["trigger_id"].(string), nil))
		Expect(trig["enabled"]).To(BeFalse())
		Expect(trig).NotTo(HaveKey("acts"))
		wf := decodeJSON(s.do("bob", http.MethodGet, "/api/chats/workflows/"+out["workflow_id"].(string), nil))
		Expect(wf["enabled"]).To(BeFalse())
		Expect(wf["acts"]).To(BeEmpty())
		Expect(wf["trigger_id"]).To(Equal(out["trigger_id"]))
	})

	It("refuses what is not an automation file", func() {
		for _, body := range []any{map[string]any{}, map[string]any{"file": map[string]any{"format": "other"}},
			map[string]any{"file": map[string]any{"format": "localai.automation/1", "name": strings.Repeat("x", 300<<10)}}} {
			Expect(s.do("alice", http.MethodPost, "/api/chats/automations/import", body).Code).To(Equal(http.StatusBadRequest))
		}
	})

	It("lets an administrator see, stop and delete a workflow without its content", func() {
		_, trigID, wfID, _ := made()
		rec := s.do("root", http.MethodGet, "/api/chats/admin/workflows", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(rec.Body.String()).NotTo(ContainSubstring("PRIVATE-"))
		Expect(decodeJSON(rec)["workflows"]).To(ConsistOf(And(HaveKeyWithValue("id", wfID), HaveKeyWithValue("owner", "alice"))))
		Expect(s.do("root", http.MethodGet, "/api/chats/admin/workflows/"+wfID+"/runs", nil).Code).To(Equal(http.StatusOK))
		Expect(s.do("root", http.MethodPost, "/api/chats/admin/workflows/"+wfID+"/disable", nil).Code).To(Equal(http.StatusOK))
		Expect(s.do("root", http.MethodDelete, "/api/chats/admin/workflows/"+wfID, nil).Code).To(Equal(http.StatusNoContent))
		Expect(s.do("alice", http.MethodGet, "/api/chats/workflows/"+wfID, nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodGet, "/api/chats/triggers/"+trigID, nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("root", http.MethodPost, "/api/chats/admin/workflows/nope/disable", nil).Code).To(Equal(http.StatusNotFound))
	})
})
